package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	sdk "github.com/apteva/app-sdk"
	"time"
)

func registrationEventData(in *RegistrationIntent, status string) map[string]any {
	data := map[string]any{
		"provider": in.Provider, "connection_id": in.ConnectionID, "status": status,
		"years": in.Years, "billing_mode": in.BillingMode,
	}
	// OVHcloud controls these settings. False would incorrectly promise they are off.
	if in.Provider != "ovhcloud" {
		data["auto_renew"] = in.AutoRenew
		data["whois_privacy"] = in.WhoisPrivacy
	}
	return data
}

func claimRegistration(ctx *sdk.AppCtx, in *RegistrationIntent, attempted string) error {
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE registration_intents SET status='processing',attempted_at=?,updated_at=? WHERE project_id=? AND token=? AND status=? AND updated_at=?`, attempted, time.Now().UTC().Format(time.RFC3339), in.ProjectID, in.Token, in.Status, in.UpdatedAt)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return apiError(409, "purchase already submitted or changed")
	}
	if err = queueDomainEvent(tx, in.ProjectID, in.Domain, "domain.registration.submitted", "submission:"+in.Token, registrationEventData(in, "processing")); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	deliverDomainEvents(ctx, in.ProjectID)
	return nil
}

type registrationOutcome struct {
	Status         string
	Raw            json.RawMessage
	Message        string
	ProviderStatus int
	ProviderDetail string
	ResolvedBy     string
	ResolvedAt     string
	Reference      string
	Note           string
}

func registrationTransition(ctx *sdk.AppCtx, in *RegistrationIntent, status string, raw json.RawMessage, message string) error {
	return registrationTransitionOutcome(ctx, in, registrationOutcome{Status: status, Raw: raw, Message: message})
}
func registrationTransitionOutcome(ctx *sdk.AppCtx, in *RegistrationIntent, out registrationOutcome) error {
	status := out.Status
	tx, err := ctx.AppDB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := `UPDATE registration_intents SET status=?,response_json=?,error_message=?,provider_status=?,provider_detail=?,resolved_by=?,resolved_at=?,resolution_reference=?,resolution_note=?,updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND token=?`
	if status == "cancelled" || status == "expired" {
		query += ` AND status='prepared'`
	}
	if status == "failed" || status == "unknown" {
		query += ` AND status NOT IN ('succeeded','cancelled','expired')`
	}
	args := []any{status, string(out.Raw), out.Message, out.ProviderStatus, out.ProviderDetail, out.ResolvedBy, out.ResolvedAt, out.Reference, out.Note, in.ProjectID, in.Token}
	if out.ResolvedBy != "" {
		// A manual close must not race a poll, resume or late reply.
		query += ` AND status=? AND operation_id='' AND CAST(updated_at AS TEXT)=?`
		args = append(args, in.Status, in.UpdatedAt)
	}
	res, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("purchase state changed; transition not permitted")
	}
	topic := "domain.registration." + status
	data := map[string]any{"provider": in.Provider, "connection_id": in.ConnectionID, "status": status}
	if out.ProviderStatus != 0 {
		data["provider_status"] = out.ProviderStatus
	}
	if out.ResolvedBy != "" {
		data["resolved_manually"] = true
	}
	if err = queueDomainEvent(tx, in.ProjectID, in.Domain, topic, "registration:"+in.Token+":"+status, data); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	deliverDomainEvents(ctx, in.ProjectID)
	return nil
}

func queueRegistrationPrepared(tx *sql.Tx, in *RegistrationIntent) error {
	data := registrationEventData(in, "prepared")
	data["expires_at"] = in.ExpiresAt.UTC().Format(time.RFC3339)
	if in.Price != "" {
		data["quoted_price"] = map[string]any{"amount": in.Price, "currency": in.Currency}
	}
	return queueDomainEvent(tx, in.ProjectID, in.Domain, "domain.registration.prepared", "prepared:"+in.Token, data)
}
