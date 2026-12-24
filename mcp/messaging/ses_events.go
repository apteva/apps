package main

import (
	"database/sql"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Amazon publishes "Rendering Failure" and "DeliveryDelay" in events, while its
// configuration API spells the same types RENDERING_FAILURE and DELIVERY_DELAY.
// Compare them without case, spaces or underscores.
// https://docs.aws.amazon.com/ses/latest/dg/event-publishing-retrieving-sns-contents.html
func sesEventName(eventType string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "_", "").Replace(eventType))
}

// sesEventSection is the JSON key holding the details of an event type.
func sesEventSection(eventType string) string {
	switch sesEventName(eventType) {
	case "RENDERINGFAILURE":
		return "failure"
	case "DELIVERYDELAY":
		return "deliveryDelay"
	}
	return strings.ToLower(eventType)
}

func sesTrackingTags(in providerSendInput) []map[string]string {
	return []map[string]string{
		{"Name": "apteva_message_id", "Value": strconv.FormatInt(in.MessageID, 10)},
		{"Name": "project_id", "Value": in.ProjectID},
	}
}

func eventTag(ev providerEvent, name string) string {
	switch tags := ev.Metadata["tags"].(type) {
	case map[string][]string:
		if values := tags[name]; len(values) == 1 {
			return values[0]
		}
	case map[string]any: // after a round trip through the unmatched queue
		if values, ok := tags[name].([]any); ok && len(values) == 1 {
			value, _ := values[0].(string)
			return value
		}
	}
	return ""
}

// sesMessageByTag finds the send behind an event whose provider ID is unknown,
// which happens when the send call timed out after SES accepted the email. The
// tags alone are not trusted: the row must be an SES send without a provider
// ID, in the tagged project, whose connection owns the event's configuration
// set, and the SNS topic must be authorized for that project.
func sesMessageByTag(ctx *sdk.AppCtx, pid, topic string, ev providerEvent) (*Message, error) {
	id, _ := strconv.ParseInt(eventTag(ev, "apteva_message_id"), 10, 64)
	project := eventTag(ev, "project_id")
	if ev.Provider != "aws-ses" || ev.ProviderMessageID == "" || id <= 0 || project == "" || (pid != "" && pid != project) {
		return nil, nil
	}
	var connectionID int64
	err := ctx.AppDB().QueryRow(`SELECT provider_connection_id FROM messages WHERE id=? AND project_id=? AND direction='out'
		AND channel='email' AND provider_slug='aws-ses' AND COALESCE(provider_message_id,'')='' AND status IN ('pending','failed')`, id, project).Scan(&connectionID)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if eventTag(ev, "ses:configuration-set") != sesConfigName(ctx, connectionID) || !snsTopicAuthorized(ctx, project, topic, "ses_bounce_topic_arn") {
		return nil, nil
	}
	header := sesMessageIDHeader(ev.ProviderMessageID, lookupConnectionCredential(ctx, connectionID, "region"))
	if _, err := ctx.AppDB().Exec(`UPDATE messages SET status='sent',status_reason='',provider_message_id=?,
		message_id_header=CASE WHEN ?<>'' THEN ? ELSE message_id_header END,
		sent_at=COALESCE(NULLIF(sent_at,''),?) WHERE id=? AND project_id=? AND COALESCE(provider_message_id,'')=''`,
		ev.ProviderMessageID, header, header, ev.OccurredAt, id, project); err != nil {
		return nil, err
	}
	return dbMessageGet(ctx.AppDB(), project, id)
}

// The platform answers 4xx before or instead of a provider call. Every other
// error (timeout, dropped connection, 5xx) leaves the outcome unknown.
var platformRejectedCall = regexp.MustCompile(`^platform \S+: http 4\d\d:`)

func sendTransportError(err error) error {
	if text := err.Error(); platformRejectedCall.MatchString(text) && !strings.Contains(text, ": http 408:") {
		return err
	}
	return &ambiguousSendError{cause: err}
}

// encodeMailbox makes a stored `"Display Name" <addr>` value safe for the wire:
// a non-ASCII name must be an RFC 2047 encoded word. Stored values stay readable.
func encodeMailbox(value string) string {
	addr, err := mail.ParseAddress(value)
	if err != nil || addr.Name == "" {
		return value
	}
	for _, r := range addr.Name {
		if r > 126 {
			return addr.String()
		}
	}
	return value
}
