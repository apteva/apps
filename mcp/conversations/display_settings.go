package main

// display_settings.go — how clients show messages and agents' work, from the
// install's settings. Conversations, widgets, React props and each viewer can
// narrow these further in the client; the server only reports the defaults.

import (
	"net/http"
	"strings"
)

const (
	activityDetailed = "detailed"
	activityCompact  = "compact"
	// activityAuto is compact for public conversations (visitors behind a
	// site or channel) and detailed for operators.
	activityAuto = "auto"
)

// CompactActivity tunes the compact bubble. The same four fields are widget
// settings and React props.
type CompactActivity struct {
	Icon       string `json:"icon"`        // tool | agent | none
	Label      string `json:"label"`       // none | title
	AfterReply string `json:"after_reply"` // hidden | steps | work
	Expandable bool   `json:"expandable"`  // tap the bubble to see the steps
}

type ActivitySettings struct {
	Display string `json:"display"` // detailed | compact | auto
	CompactActivity
}

type DisplaySettings struct {
	MessageStatus bool             `json:"message_status"`
	Activity      ActivitySettings `json:"activity"`
	// AgentViews: who gets views an agent asks to open beside the chat.
	// operator (default) leaves visitors of public chats alone.
	AgentViews string `json:"agent_views"` // operator | all | off
	// PastedText: show long pastes as a block instead of filling the input.
	PastedText bool `json:"pasted_text"`
}

func oneOf(value, fallback string, allowed ...string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return fallback
}

func (a *App) displaySettings(r *http.Request) DisplaySettings {
	get := func(string) string { return "" }
	if ctx := a.appCtx(r); ctx != nil {
		get = ctx.Config().Get
	}
	return DisplaySettings{
		MessageStatus: strings.TrimSpace(strings.ToLower(get("message_status"))) != "false",
		PastedText:    strings.TrimSpace(strings.ToLower(get("pasted_text"))) != "false",
		AgentViews:    oneOf(get("agent_views"), "operator", "operator", "all", "off"),
		Activity: ActivitySettings{
			Display: oneOf(get("activity_display"), activityDetailed, activityDetailed, activityCompact, activityAuto),
			CompactActivity: CompactActivity{
				Icon:       oneOf(get("compact_icon"), "tool", "tool", "agent", "none"),
				Label:      oneOf(get("compact_label"), "none", "none", "title"),
				AfterReply: oneOf(get("compact_after_reply"), "hidden", "hidden", "steps", "work"),
				Expandable: strings.TrimSpace(strings.ToLower(get("compact_expandable"))) != "false",
			},
		},
	}
}

// GET /display-settings → DisplaySettings
func (a *App) handleDisplaySettings(w http.ResponseWriter, r *http.Request) {
	if _, _, err := requestIdentity(r); err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	writeJSON(w, a.displaySettings(r))
}
