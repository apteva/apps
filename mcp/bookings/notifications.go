package main

// Invitee emails through Messaging.
//
// A booking change queues rows in booking_notifications; rows that are due
// are sent right away in the background and the "invitee-emails" worker
// retries the rest and sends reminders when they come due. Each email is
// rendered when it is sent, from the booking as it is then, and goes out
// with a Messaging idempotency key per row, so a retry never sends twice.

import (
	"context"
	"encoding/base64"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	notifyConfirmation = "confirmation"
	notifyRescheduled  = "rescheduled"
	notifyCancelled    = "cancelled"
	notifyReminder24h  = "reminder_24h"
	notifyReminder1h   = "reminder_1h"

	notificationBatch       = 50
	notificationMaxAttempts = 6
	notificationStaleClaim  = 5 * time.Minute
	// A reminder that would go out within this window of the booking change
	// is not scheduled: the confirmation or change notice just went out.
	reminderMinLead = 30 * time.Minute
)

var (
	// nowFunc and notifyInline are swapped by tests.
	nowFunc      = func() time.Time { return time.Now().UTC() }
	notifyInline = false
	// messagingBound reports whether the install has Messaging connected.
	// It is only consulted after a send fails, to tell "not connected"
	// (skipped) from a send error (retried).
	messagingBound = func(ctx *sdk.AppCtx) bool { return ctx.IntegrationFor("messaging") != nil }

	reminderLeads = []struct {
		kind string
		lead time.Duration
	}{{notifyReminder24h, 24 * time.Hour}, {notifyReminder1h, time.Hour}}
)

type bookingNotification struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	ScheduledFor string `json:"scheduled_for"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	MessageID    int64  `json:"message_id,omitempty"`
	Error        string `json:"error,omitempty"`
	SentAt       string `json:"sent_at,omitempty"`
}

func notifyTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// queueInviteeEmails records the emails a booking change calls for and
// starts sending the ones that are due. event is created, rescheduled,
// cancelled, completed or no_show. Errors are logged, never returned: the
// booking change has already been committed.
func (a *App) queueInviteeEmails(ctx *sdk.AppCtx, pid string, bt *BookingType, b *Booking, event string) {
	if b == nil {
		return
	}
	db := ctx.AppDB()
	now := nowFunc()
	logErr := func(step string, err error) {
		if err != nil {
			ctx.Logger().Warn("bookings invitee email queue failed", "step", step, "err", err.Error(), "booking_id", b.ID, "event", event)
		}
	}
	if event != "created" {
		// Anything still waiting describes the booking as it was.
		_, err := db.Exec(`UPDATE booking_notifications SET status='superseded', updated_at=? WHERE booking_id=? AND project_id=? AND status='pending'`,
			notifyTime(now), b.ID, pid)
		logErr("supersede", err)
	}
	if event == "rescheduled" || event == "cancelled" {
		_, err := db.Exec(`UPDATE bookings SET ics_sequence=ics_sequence+1 WHERE id=? AND project_id=?`, b.ID, pid)
		logErr("ics sequence", err)
		b.ICSSequence++
	}
	if bt == nil || !bt.EmailEnabled || b.InviteeEmail == "" {
		return
	}
	insert := func(kind string, at time.Time) {
		_, err := db.Exec(`INSERT INTO booking_notifications(project_id, booking_id, kind, scheduled_for, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?)`,
			pid, b.ID, kind, notifyTime(at), notifyTime(now), notifyTime(now))
		logErr("insert "+kind, err)
	}
	switch event {
	case "created":
		insert(notifyConfirmation, now)
		a.scheduleReminders(b, now, insert)
	case "rescheduled":
		insert(notifyRescheduled, now)
		a.scheduleReminders(b, now, insert)
	case "cancelled":
		insert(notifyCancelled, now)
	default:
		return
	}
	a.kickNotifications(ctx, b.ID)
}

func (a *App) scheduleReminders(b *Booking, now time.Time, insert func(string, time.Time)) {
	start, err := time.Parse(time.RFC3339, b.StartAt)
	if err != nil {
		return
	}
	for _, r := range reminderLeads {
		at := start.Add(-r.lead)
		if at.After(now.Add(reminderMinLead)) {
			insert(r.kind, at)
		}
	}
}

// kickNotifications sends a booking's due emails without holding up the
// request that changed it.
func (a *App) kickNotifications(ctx *sdk.AppCtx, bookingID int64) {
	run := func() {
		if _, err := a.dispatchDueNotifications(ctx, notificationBatch, bookingID); err != nil {
			ctx.Logger().Warn("bookings invitee email send failed", "err", err.Error(), "booking_id", bookingID)
		}
	}
	if notifyInline {
		run()
		return
	}
	go run()
}

func (a *App) notificationWorker() sdk.Worker {
	return sdk.Worker{Name: "invitee-emails", Schedule: "@every 30s", Run: func(_ context.Context, app *sdk.AppCtx) error {
		_, err := a.dispatchDueNotifications(app, notificationBatch, 0)
		return err
	}}
}

// dispatchDueNotifications sends due emails, all bookings when bookingID is
// 0, and returns how many rows it settled.
func (a *App) dispatchDueNotifications(ctx *sdk.AppCtx, limit int, bookingID int64) (int, error) {
	db := ctx.AppDB()
	now := nowFunc()
	// A sender that died mid-send leaves its claim behind; hand it back.
	if _, err := db.Exec(`UPDATE booking_notifications SET status='pending', claimed_at='' WHERE status='sending' AND claimed_at<?`,
		notifyTime(now.Add(-notificationStaleClaim))); err != nil {
		return 0, err
	}
	query := `SELECT id FROM booking_notifications WHERE status='pending' AND scheduled_for<=? AND (next_attempt_at='' OR next_attempt_at<=?)`
	args := []any{notifyTime(now), notifyTime(now)}
	if bookingID > 0 {
		query += ` AND booking_id=?`
		args = append(args, bookingID)
	}
	query += ` ORDER BY scheduled_for, id LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(query, args...)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	settled := 0
	for _, id := range ids {
		claimed, err := db.Exec(`UPDATE booking_notifications SET status='sending', claimed_at=?, updated_at=? WHERE id=? AND status='pending'`,
			notifyTime(now), notifyTime(now), id)
		if err != nil {
			return settled, err
		}
		if n, _ := claimed.RowsAffected(); n == 0 {
			continue // another sender has it
		}
		a.sendNotification(ctx, id)
		settled++
	}
	return settled, nil
}

func (a *App) sendNotification(ctx *sdk.AppCtx, id int64) {
	db := ctx.AppDB()
	var pid, kind string
	var bookingID int64
	var attempts int
	if err := db.QueryRow(`SELECT project_id, booking_id, kind, attempts FROM booking_notifications WHERE id=?`, id).Scan(&pid, &bookingID, &kind, &attempts); err != nil {
		ctx.Logger().Warn("bookings notification load failed", "err", err.Error(), "notification_id", id)
		return
	}
	settle := func(status string, messageID int64, reason string) {
		now := notifyTime(nowFunc())
		sentAt := ""
		if status == "sent" {
			sentAt = now
		}
		if _, err := db.Exec(`UPDATE booking_notifications SET status=?, message_id=?, error=?, sent_at=?, claimed_at='', updated_at=? WHERE id=?`,
			status, messageID, truncate(reason, 500), sentAt, now, id); err != nil {
			ctx.Logger().Warn("bookings notification settle failed", "err", err.Error(), "notification_id", id)
		}
	}
	b, err := loadBookingByID(ctx, pid, bookingID)
	if err != nil {
		settle("pending", 0, err.Error()) // DB hiccup: the stale-claim sweep retries
		return
	}
	if b == nil {
		settle("skipped", 0, "booking no longer exists")
		return
	}
	bt, err := loadBookingTypeByID(ctx, pid, b.BookingTypeID)
	if err != nil {
		settle("pending", 0, err.Error())
		return
	}
	if bt == nil || !bt.EmailEnabled {
		settle("skipped", 0, "invitee emails are turned off for this booking type")
		return
	}
	active := b.Status == "confirmed" || b.Status == "rescheduled"
	switch kind {
	case notifyReminder24h, notifyReminder1h:
		if !active {
			settle("superseded", 0, "booking is "+b.Status)
			return
		}
		if start, err := time.Parse(time.RFC3339, b.StartAt); err == nil && !start.After(nowFunc()) {
			settle("skipped", 0, "meeting already started")
			return
		}
	case notifyConfirmation, notifyRescheduled:
		if !active {
			settle("superseded", 0, "booking is "+b.Status)
			return
		}
	}
	content := renderInviteeEmail(kind, bt, b, emailLinks{
		Manage:  publicManageURL(ctx, pid, b.CancellationToken),
		BookNew: publicBookingURL(ctx, pid, bt.Slug),
	})
	sendArgs := map[string]any{
		"channel":         "email",
		"to":              b.InviteeEmail,
		"subject":         content.Subject,
		"body":            content.Text,
		"body_html":       content.HTML,
		"idempotency_key": "bookings:" + pid + ":notification:" + strconv.FormatInt(id, 10),
	}
	if bt.EmailSender != "" {
		sendArgs["from"] = bt.EmailSender
	}
	if bt.EmailFromName != "" {
		sendArgs["from_name"] = bt.EmailFromName
	}
	if bt.EmailReplyTo != "" {
		sendArgs["reply_to"] = bt.EmailReplyTo
	}
	if content.ICS != "" {
		sendArgs["attachments"] = []map[string]any{{
			"filename":       content.ICSFilename,
			"content_type":   "text/calendar; charset=UTF-8; method=" + content.ICSMethod,
			"content_base64": base64.StdEncoding.EncodeToString([]byte(content.ICS)),
			"disposition":    "attachment",
		}}
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = ctx.WithProject(pid).PlatformAPI().CallAppResult("messaging", "send_message", sendArgs, &out)
	if err == nil {
		settle("sent", out.ID, "")
		a.recordEvent(ctx, pid, bookingID, "email_sent", map[string]any{"kind": kind, "notification_id": id, "message_id": out.ID})
		return
	}
	reason := err.Error()
	switch {
	case !messagingBound(ctx.WithProject(pid)):
		settle("skipped", 0, "Messaging is not connected: "+reason)
	case strings.Contains(reason, "recipient_suppressed"):
		settle("failed", 0, reason)
	default:
		attempts++
		if attempts >= notificationMaxAttempts {
			settle("failed", 0, reason)
			break
		}
		backoff := time.Minute << (attempts - 1)
		if backoff > time.Hour {
			backoff = time.Hour
		}
		next := notifyTime(nowFunc().Add(backoff))
		if _, uerr := db.Exec(`UPDATE booking_notifications SET status='pending', attempts=?, next_attempt_at=?, error=?, claimed_at='', updated_at=? WHERE id=?`,
			attempts, next, truncate(reason, 500), notifyTime(nowFunc()), id); uerr != nil {
			ctx.Logger().Warn("bookings notification retry schedule failed", "err", uerr.Error(), "notification_id", id)
		}
	}
	ctx.Logger().Warn("bookings invitee email not sent", "err", reason, "notification_id", id, "kind", kind)
}

func listBookingNotifications(ctx *sdk.AppCtx, pid string, bookingID int64) ([]bookingNotification, error) {
	rows, err := ctx.AppDB().Query(`SELECT id, kind, scheduled_for, status, attempts, message_id, error, sent_at
		FROM booking_notifications WHERE project_id=? AND booking_id=? ORDER BY scheduled_for, id`, pid, bookingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []bookingNotification{}
	for rows.Next() {
		var n bookingNotification
		if err := rows.Scan(&n.ID, &n.Kind, &n.ScheduledFor, &n.Status, &n.Attempts, &n.MessageID, &n.Error, &n.SentAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

// ─── Rendering ────────────────────────────────────────────────────

type emailLinks struct{ Manage, BookNew string }

type emailContent struct {
	Subject, Text, HTML string
	ICS, ICSMethod      string
	ICSFilename         string
}

type emailStrings struct {
	subject, lead                                  map[string]string
	greeting, when, duration, minutes, join, where string
	phone, manage, bookNew, signoff                string
}

var inviteeEmailText = map[string]emailStrings{
	"en": {
		subject: map[string]string{
			notifyConfirmation: "Confirmed: %s on %s",
			notifyRescheduled:  "New time: %s on %s",
			notifyCancelled:    "Cancelled: %s on %s",
			notifyReminder24h:  "Reminder: %s on %s",
			notifyReminder1h:   "Starting soon: %s at %s",
		},
		lead: map[string]string{
			notifyConfirmation: "Your meeting is confirmed.",
			notifyRescheduled:  "Your meeting has a new time.",
			notifyCancelled:    "Your meeting has been cancelled.",
			notifyReminder24h:  "A reminder of your upcoming meeting.",
			notifyReminder1h:   "Your meeting starts in about an hour.",
		},
		greeting: "Hi %s,", when: "When", duration: "Duration", minutes: "%d minutes",
		join: "Join", where: "Where", phone: "Phone call",
		manage:  "Need to change it? Reschedule or cancel here:",
		bookNew: "Want another time? Book again here:",
		signoff: "See you soon,",
	},
	"fr": {
		subject: map[string]string{
			notifyConfirmation: "Confirmé : %s le %s",
			notifyRescheduled:  "Nouvel horaire : %s le %s",
			notifyCancelled:    "Annulé : %s du %s",
			notifyReminder24h:  "Rappel : %s le %s",
			notifyReminder1h:   "Bientôt : %s à %s",
		},
		lead: map[string]string{
			notifyConfirmation: "Votre rendez-vous est confirmé.",
			notifyRescheduled:  "Votre rendez-vous a un nouvel horaire.",
			notifyCancelled:    "Votre rendez-vous a été annulé.",
			notifyReminder24h:  "Petit rappel de votre prochain rendez-vous.",
			notifyReminder1h:   "Votre rendez-vous commence dans environ une heure.",
		},
		greeting: "Bonjour %s,", when: "Quand", duration: "Durée", minutes: "%d minutes",
		join: "Rejoindre", where: "Lieu", phone: "Appel téléphonique",
		manage:  "Besoin de changer ? Déplacez ou annulez ici :",
		bookNew: "Un autre horaire ? Réservez à nouveau ici :",
		signoff: "À bientôt,",
	},
}

func renderInviteeEmail(kind string, bt *BookingType, b *Booking, links emailLinks) emailContent {
	lang := bt.EmailLanguage
	t, ok := inviteeEmailText[lang]
	if !ok {
		lang, t = "en", inviteeEmailText["en"]
	}
	loc := emailLocation(bt, b)
	start, _ := time.Parse(time.RFC3339, b.StartAt)
	start = start.In(loc)
	day := formatEmailDay(start, lang)
	clock := formatEmailClock(start, lang)
	tzName := loc.String()
	subjectWhen := day
	if kind == notifyReminder1h {
		subjectWhen = clock
	}
	subject := fmt.Sprintf(t.subject[kind], bt.Title, subjectWhen)

	name := strings.TrimSpace(b.InviteeName)
	if name == "" {
		name = b.InviteeEmail
	}
	whenLine := day + ", " + clock + " (" + tzName + ")"
	if lang == "fr" {
		whenLine = day + " à " + clock + " (" + tzName + ")"
	}
	type row struct{ label, value, link string }
	details := []row{{t.when, whenLine, ""}, {t.duration, fmt.Sprintf(t.minutes, bt.DurationMinutes), ""}}
	if kind != notifyCancelled {
		switch {
		case b.CallsGuestJoinURL != "":
			details = append(details, row{t.join, b.CallsGuestJoinURL, b.CallsGuestJoinURL})
		case bt.LocationKind == "external_url" && bt.LocationValue != "":
			details = append(details, row{t.join, bt.LocationValue, bt.LocationValue})
		case bt.LocationKind == "phone":
			value := t.phone
			if bt.LocationValue != "" {
				value += ": " + bt.LocationValue
			}
			details = append(details, row{t.where, value, ""})
		case bt.LocationKind == "in_person" && bt.LocationValue != "":
			details = append(details, row{t.where, bt.LocationValue, ""})
		}
	}
	footerText, footerLink := t.manage, links.Manage
	if kind == notifyCancelled {
		footerText, footerLink = t.bookNew, links.BookNew
	}
	signer := bt.EmailFromName

	var text strings.Builder
	fmt.Fprintf(&text, t.greeting+"\n\n%s\n\n%s\n", name, t.lead[kind], bt.Title)
	for _, d := range details {
		fmt.Fprintf(&text, "%s: %s\n", d.label, d.value)
	}
	if footerLink != "" {
		fmt.Fprintf(&text, "\n%s\n%s\n", footerText, footerLink)
	}
	fmt.Fprintf(&text, "\n%s\n", t.signoff)
	if signer != "" {
		text.WriteString(signer + "\n")
	}

	esc := html.EscapeString
	var body strings.Builder
	body.WriteString(`<div style="font-family:-apple-system,Segoe UI,Helvetica,Arial,sans-serif;font-size:15px;line-height:1.5;color:#1f2328;max-width:560px">`)
	fmt.Fprintf(&body, `<p>%s</p><p>%s</p>`, esc(fmt.Sprintf(t.greeting, name)), esc(t.lead[kind]))
	fmt.Fprintf(&body, `<p style="font-size:17px;font-weight:600;margin:20px 0 8px">%s</p><table style="border-collapse:collapse">`, esc(bt.Title))
	for _, d := range details {
		value := esc(d.value)
		if d.link != "" {
			value = fmt.Sprintf(`<a href="%s">%s</a>`, esc(d.link), esc(d.value))
		}
		fmt.Fprintf(&body, `<tr><td style="padding:2px 16px 2px 0;color:#59636e;vertical-align:top">%s</td><td style="padding:2px 0">%s</td></tr>`, esc(d.label), value)
	}
	body.WriteString(`</table>`)
	if footerLink != "" {
		fmt.Fprintf(&body, `<p style="margin-top:20px">%s<br><a href="%s">%s</a></p>`, esc(footerText), esc(footerLink), esc(footerLink))
	}
	fmt.Fprintf(&body, `<p>%s`, esc(t.signoff))
	if signer != "" {
		fmt.Fprintf(&body, `<br>%s`, esc(signer))
	}
	body.WriteString(`</p></div>`)

	content := emailContent{Subject: subject, Text: text.String(), HTML: body.String()}
	if kind == notifyConfirmation || kind == notifyRescheduled || kind == notifyCancelled {
		content.ICS, content.ICSMethod = buildICS(kind, bt, b, links)
		content.ICSFilename = "invite.ics"
		if kind == notifyCancelled {
			content.ICSFilename = "cancel.ics"
		}
	}
	return content
}

// emailLocation picks the invitee's own timezone when the booking page
// sent one, otherwise the booking type's.
func emailLocation(bt *BookingType, b *Booking) *time.Location {
	for _, name := range []string{b.InviteeTimezone, bt.Timezone, b.Timezone} {
		if name == "" {
			continue
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.UTC
}

var (
	frDays   = []string{"dimanche", "lundi", "mardi", "mercredi", "jeudi", "vendredi", "samedi"}
	frMonths = []string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
)

func formatEmailDay(t time.Time, lang string) string {
	if lang == "fr" {
		return fmt.Sprintf("%s %d %s %d", frDays[t.Weekday()], t.Day(), frMonths[t.Month()-1], t.Year())
	}
	return t.Format("Monday, January 2, 2006")
}

func formatEmailClock(t time.Time, lang string) string {
	if lang == "fr" {
		return t.Format("15:04")
	}
	return t.Format("3:04 PM")
}

// buildICS returns a calendar invite and its iTIP method. With a known
// organizer address (the type's sender or reply-to) it is a REQUEST or
// CANCEL that updates the same event in the invitee's calendar; without
// one it is a PUBLISH, which calendars import but cannot tie to a sender.
func buildICS(kind string, bt *BookingType, b *Booking, links emailLinks) (string, string) {
	organizer := bt.EmailSender
	if organizer == "" {
		organizer = bt.EmailReplyTo
	}
	method := "PUBLISH"
	if organizer != "" {
		method = "REQUEST"
		if kind == notifyCancelled {
			method = "CANCEL"
		}
	}
	start, _ := time.Parse(time.RFC3339, b.StartAt)
	end, _ := time.Parse(time.RFC3339, b.EndAt)
	stamp := func(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
	status := "CONFIRMED"
	if kind == notifyCancelled {
		status = "CANCELLED"
	}
	location := ""
	if kind != notifyCancelled {
		location = calendarLocation(bt, b)
	}
	description := []string{}
	if location != "" && strings.HasPrefix(location, "http") {
		description = append(description, location)
	}
	if links.Manage != "" && kind != notifyCancelled {
		description = append(description, links.Manage)
	}
	lines := []string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//Apteva//Bookings//EN",
		"CALSCALE:GREGORIAN",
		"METHOD:" + method,
		"BEGIN:VEVENT",
		fmt.Sprintf("UID:booking-%d-%s@bookings.apteva", b.ID, icsSafeID(b.ProjectID)),
		"SEQUENCE:" + strconv.Itoa(b.ICSSequence),
		"DTSTAMP:" + stamp(nowFunc()),
		"DTSTART:" + stamp(start),
		"DTEND:" + stamp(end),
		"SUMMARY:" + icsText(bt.Title),
		"STATUS:" + status,
	}
	if location != "" {
		lines = append(lines, "LOCATION:"+icsText(location))
	}
	if len(description) > 0 {
		lines = append(lines, "DESCRIPTION:"+icsText(strings.Join(description, "\n")))
	}
	if organizer != "" {
		org := "ORGANIZER"
		if bt.EmailFromName != "" {
			org += ";CN=" + icsParam(bt.EmailFromName)
		}
		lines = append(lines, org+":mailto:"+organizer)
		att := "ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;RSVP=FALSE"
		if b.InviteeName != "" {
			att += ";CN=" + icsParam(b.InviteeName)
		}
		lines = append(lines, att+":mailto:"+b.InviteeEmail)
	}
	lines = append(lines, "END:VEVENT", "END:VCALENDAR")
	var out strings.Builder
	for _, line := range lines {
		out.WriteString(icsFold(line))
		out.WriteString("\r\n")
	}
	return out.String(), method
}

func icsText(s string) string {
	r := strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)
	return r.Replace(s)
}

func icsParam(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '"' || r == '\r' || r == '\n' || r < 0x20 {
			return -1
		}
		return r
	}, s)
	return `"` + s + `"`
}

func icsSafeID(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, s)
}

// icsFold splits a content line into 75-octet pieces without breaking a
// UTF-8 sequence (RFC 5545 §3.1).
func icsFold(line string) string {
	if len(line) <= 75 {
		return line
	}
	var out strings.Builder
	limit := 75
	for len(line) > limit {
		cut := limit
		for cut > 0 && line[cut]&0xC0 == 0x80 {
			cut--
		}
		out.WriteString(line[:cut])
		out.WriteString("\r\n ")
		line = line[cut:]
		limit = 74 // continuation lines start with a space
	}
	out.WriteString(line)
	return out.String()
}
