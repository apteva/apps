package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// SaaS v0.19.0 -- setting metadata on an existing account.
//
// saas_account_metadata_set merges top-level keys into the account's
// metadata in one SQL UPDATE (json_set / json_remove), so it never overwrites
// keys SaaS writes at the same moment. Keys SaaS owns are refused; checkout
// metadata drops them the same way.

// saasOwnedAccountKeys are the top-level account metadata keys SaaS writes.
var saasOwnedAccountKeys = []string{
	"checkout_id", "subscription_id", "checkout_status",
	"trial_ends_at", "payment_required_at", "payment_method_missing", "payment_method_id",
	"trial_reminder_sent_at", "trial_reminder_attempted_at",
	"past_due_since", "unpaid_grace_until",
	"cancel_at_period_end", cancelScheduledKey, "subscription_cancel", cancelGraceKey, "cancel_grace_until",
	"provisioning", includedUsageStateKey,
	"previous_plan_key", "plan_changed_at", "last_plan_change_id",
	// Written under these by saas_connection_ensure and add-on actions.
	"connections", "addons",
}

const accountMetadataMaxBytes = 16 << 10

// reservedAccountKeys is saasOwnedAccountKeys plus the first segment of every
// path a plan or add-on action stores its result to in this project.
func reservedAccountKeys(db *sql.DB, pid string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range saasOwnedAccountKeys {
		out[k] = "owned by SaaS"
	}
	rows, err := db.Query(`SELECT plan_key, store_json FROM saas_plan_actions WHERE project_id=?`, pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, store string
		if err := rows.Scan(&owner, &store); err != nil {
			return nil, err
		}
		var targets map[string]any
		_ = json.Unmarshal([]byte(store), &targets)
		for target := range targets {
			first := strings.SplitN(normalizeStoreTarget(target), ".", 2)[0]
			if first == "" {
				continue
			}
			if _, taken := out[first]; !taken {
				if k := addonKeyOf(owner); k != "" {
					out[first] = "stored by add-on " + k + "'s actions"
				} else {
					out[first] = "stored by plan " + owner + "'s actions"
				}
			}
		}
	}
	return out, rows.Err()
}

// stripReservedKeys drops SaaS-owned keys from caller metadata (checkout).
func stripReservedKeys(meta map[string]any, reserved map[string]string) map[string]any {
	if meta == nil {
		return nil
	}
	out := make(map[string]any, len(meta))
	for k, v := range meta {
		if _, ok := reserved[k]; !ok {
			out[k] = v
		}
	}
	return out
}

func validateMetadataKey(k string) error {
	if strings.TrimSpace(k) == "" {
		return errors.New("metadata keys must not be empty")
	}
	if len(k) > 128 {
		return fmt.Errorf("metadata key %q is longer than 128 characters", k[:32]+"…")
	}
	if strings.ContainsAny(k, "\"\\") {
		return fmt.Errorf("metadata key %q must not contain quotes or backslashes", k)
	}
	return nil
}

func jsonKeyPath(k string) string { return `$."` + k + `"` }

func (a *App) toolAccountMetadataSet(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pid, err := requireProject(ctx, args)
	if err != nil {
		return nil, err
	}
	db := ctx.AppDB()
	acct, err := dbAccountGet(db, pid, strArg(args, "account_id"))
	if err != nil || acct == nil {
		return nil, firstErr(err, errors.New("account not found"))
	}
	patch, ok := args["metadata"].(map[string]any)
	if !ok {
		return nil, errors.New("metadata must be an object")
	}
	if len(patch) == 0 {
		return nil, errors.New("metadata has no keys to set")
	}
	if b, _ := json.Marshal(patch); len(b) > accountMetadataMaxBytes {
		return nil, fmt.Errorf("metadata is %d bytes as JSON; the limit is %d", len(b), accountMetadataMaxBytes)
	}
	reserved, err := reservedAccountKeys(db, pid)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var setPaths []string
	set, unset := []string{}, []string{}
	var vals []any
	for _, k := range keys {
		if err := validateMetadataKey(k); err != nil {
			return nil, err
		}
		if why, ok := reserved[k]; ok {
			return nil, fmt.Errorf("metadata key %q is %s and can't be set", k, why)
		}
		if patch[k] == nil {
			unset = append(unset, k)
			continue
		}
		raw, err := json.Marshal(patch[k])
		if err != nil {
			return nil, fmt.Errorf("metadata.%s: %w", k, err)
		}
		setPaths = append(setPaths, "?, json(?)")
		vals = append(vals, jsonKeyPath(k), string(raw))
		set = append(set, k)
	}
	expr := `CASE WHEN json_valid(metadata_json) AND json_type(metadata_json)='object' THEN metadata_json ELSE '{}' END`
	if len(setPaths) > 0 {
		expr = `json_set(` + expr + `, ` + strings.Join(setPaths, ", ") + `)`
	}
	if len(unset) > 0 {
		ph := make([]string, len(unset))
		for i, k := range unset {
			ph[i] = "?"
			vals = append(vals, jsonKeyPath(k))
		}
		expr = `json_remove(` + expr + `, ` + strings.Join(ph, ", ") + `)`
	}
	vals = append(vals, pid, acct.ID)
	res, err := db.Exec(`UPDATE saas_accounts SET metadata_json=`+expr+`, updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND id=?`, vals...)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("account not found")
	}
	pricing.invalidateAccount(pid, acct.ID)
	payload := map[string]any{"account_id": acct.ID, "set": set, "unset": unset}
	_ = recordEvent(db, pid, acct.ID, "account.metadata_changed", "saas", payload)
	ctx.EmitWithProject("saas.account.metadata_changed", pid, payload)
	updated, err := dbAccountGet(db, pid, acct.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"account": updated, "set": set, "unset": unset}, nil
}

// accountMetadataFilter adds metadata_key / metadata_value to account search.
func accountMetadataFilter(args map[string]any) (string, []any, error) {
	key := strArg(args, "metadata_key")
	value, hasValue := args["metadata_value"]
	if key == "" {
		if hasValue && value != nil {
			return "", nil, errors.New("metadata_value needs metadata_key")
		}
		return "", nil, nil
	}
	if err := validateMetadataKey(key); err != nil {
		return "", nil, err
	}
	if !hasValue || value == nil {
		return "json_type(a.metadata_json, ?) IS NOT NULL AND json_type(a.metadata_json, ?) <> 'null'", []any{jsonKeyPath(key), jsonKeyPath(key)}, nil
	}
	switch v := value.(type) {
	case string, float64, int, int64, json.Number:
		return "json_extract(a.metadata_json, ?) = ?", []any{jsonKeyPath(key), v}, nil
	case bool:
		return "json_type(a.metadata_json, ?) = ?", []any{jsonKeyPath(key), map[bool]string{true: "true", false: "false"}[v]}, nil
	default:
		return "", nil, errors.New("metadata_value must be a string, number or boolean")
	}
}
