package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Forwarding to outside numbers.
//
// An outside number is a routing destination of kind pstn or sip. Every way
// of reaching one (a flow step, a ring group, a queue, a transfer) places the
// second call through placeForwardLeg, so the settings and the safety rules in
// this file apply to all of them.

// ─── Settings of one outside number ────────────────────────────────────────

const (
	forwardAudioMusic   = "music"
	forwardAudioRinging = "ringing"
	forwardAudioSilence = "silence"

	forwardCallerIDCompany = "company"
	forwardCallerIDCaller  = "caller"

	// forwardAnyCountry in a project's allowed countries allows every country.
	forwardAnyCountry = "*"

	forwardAnnouncementMax = 500
	forwardCallLimitMax    = 100
	forwardAcceptKey       = "1"
)

// How long the person at the outside number has to press the accept key.
var forwardAcceptWait = 20 * time.Second

// forwardSettings is the "forward" object of a pstn or sip destination's
// config. The zero value forwards automatically: hold music for the caller,
// the company number shown, no accept key and no limit on calls at once.
type forwardSettings struct {
	// CallerAudio is what an already answered caller hears while the outside
	// phone rings: music (the project's hold music), ringing or silence.
	CallerAudio string `json:"caller_audio,omitempty"`
	// AcceptKey makes the person at the outside number press 1 before the
	// caller is connected, so a voicemail or a pocket answer does not take
	// the call.
	AcceptKey bool `json:"accept_key,omitempty"`
	// Announcement is spoken to the person at the outside number before the
	// caller is connected. {{line}} and {{caller}} are replaced.
	Announcement string `json:"announcement,omitempty"`
	// CallerID is the number shown at the outside phone: company (the line
	// the caller dialed) or caller (the caller's own number, where the carrier
	// allows it).
	CallerID string `json:"caller_id,omitempty"`
	// CallLimit is how many calls the number takes at once. 0 is no limit.
	CallLimit int `json:"concurrent_call_limit,omitempty"`
	// MaxDurationSec ends a forwarded call after this long. 0 uses the
	// project's limit.
	MaxDurationSec int `json:"max_duration_sec,omitempty"`
}

func (s forwardSettings) callerAudio() string {
	return firstNonEmpty(s.CallerAudio, forwardAudioMusic)
}

func (s forwardSettings) showsCaller() bool { return s.CallerID == forwardCallerIDCaller }

// screens reports whether the outside leg has a step of its own before the
// caller is connected: a spoken announcement, an accept key, or both.
func (s forwardSettings) screens() bool {
	return s.AcceptKey || strings.TrimSpace(s.Announcement) != ""
}

// readForwardSettings reads and checks a destination config's forward object.
// present is false when the config has none.
func readForwardSettings(raw string) (settings forwardSettings, present bool, err error) {
	var config struct {
		Forward *forwardSettings `json:"forward"`
	}
	if raw == "" {
		return forwardSettings{}, false, nil
	}
	if err = json.Unmarshal([]byte(raw), &config); err != nil {
		return forwardSettings{}, false, errors.New("invalid forward settings")
	}
	if config.Forward == nil {
		return forwardSettings{}, false, nil
	}
	s := *config.Forward
	s.CallerAudio = strings.TrimSpace(s.CallerAudio)
	s.CallerID = strings.TrimSpace(s.CallerID)
	s.Announcement = strings.TrimSpace(s.Announcement)
	switch s.CallerAudio {
	case "", forwardAudioMusic, forwardAudioRinging, forwardAudioSilence:
	default:
		return s, true, errors.New("forward.caller_audio must be music, ringing or silence")
	}
	switch s.CallerID {
	case "", forwardCallerIDCompany, forwardCallerIDCaller:
	default:
		return s, true, errors.New("forward.caller_id must be company or caller")
	}
	if len(s.Announcement) > forwardAnnouncementMax {
		return s, true, fmt.Errorf("forward.announcement must be at most %d characters", forwardAnnouncementMax)
	}
	if s.CallLimit < 0 || s.CallLimit > forwardCallLimitMax {
		return s, true, fmt.Errorf("forward.concurrent_call_limit must be between 0 and %d", forwardCallLimitMax)
	}
	if s.MaxDurationSec != 0 && (s.MaxDurationSec < 60 || s.MaxDurationSec > maximumConnectedDurationSec) {
		return s, true, fmt.Errorf("forward.max_duration_sec must be 0 or between 60 and %d", maximumConnectedDurationSec)
	}
	return s, true, nil
}

// forwardSettingsOf is the settings of an offer or destination, defaults
// applied. A config that fails its checks forwards with the defaults.
func forwardSettingsOf(raw string) forwardSettings {
	s, _, err := readForwardSettings(raw)
	if err != nil {
		return forwardSettings{}
	}
	return s
}

// forwardAnnouncementText is the text spoken to the person at the outside
// number, with the accept instruction when a key is required.
func forwardAnnouncementText(s forwardSettings, line, caller string, hidden bool) string {
	text := strings.TrimSpace(s.Announcement)
	if text == "" && s.AcceptKey {
		text = "You have a call from {{line}}."
	}
	shown := spokenNumber(caller)
	if hidden || caller == "" {
		shown = "a hidden number"
	}
	text = strings.NewReplacer("{{line}}", spokenNumber(line), "{{caller}}", shown).Replace(text)
	if s.AcceptKey {
		text = strings.TrimSpace(text + " Press " + forwardAcceptKey + " to take the call.")
	}
	return text
}

// spokenNumber spaces a number's digits so a speech engine reads them one by
// one instead of as an amount.
func spokenNumber(number string) string {
	var b strings.Builder
	for _, r := range number {
		if r >= '0' && r <= '9' {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return number
	}
	return b.String()
}

// ─── Project rules ─────────────────────────────────────────────────────────

// forwardRules are a project's limits on where calls may be forwarded and, for
// DialCountryCodes and BlockPremium, on ordinary outbound calls.
type forwardRules struct {
	// AllowedCountryCodes are calling codes without the plus sign. Empty
	// allows the countries of the project's own numbers; "*" allows any.
	AllowedCountryCodes []string `json:"allowed_country_codes"`
	// BlockPremium refuses known premium-rate and satellite ranges.
	BlockPremium bool `json:"block_premium"`
	// DialCountryCodes are the calling codes ordinary outbound calls may
	// reach. Empty allows any.
	DialCountryCodes []string `json:"dial_country_codes"`
}

// forwardRefusal is a forward the rules do not allow.
type forwardRefusal struct {
	Code    string
	Message string
}

func (e *forwardRefusal) Error() string { return e.Message }

func (a *App) forwardRules(project string) (forwardRules, error) {
	rules := forwardRules{AllowedCountryCodes: []string{}, BlockPremium: true, DialCountryCodes: []string{}}
	var codes, dial string
	var premium int
	err := a.db().db.QueryRow(`SELECT allowed_country_codes,block_premium,dial_country_codes FROM forwarding_rules WHERE project_id=?`, project).Scan(&codes, &premium, &dial)
	if errors.Is(err, sql.ErrNoRows) {
		return rules, nil
	}
	if err != nil {
		return rules, err
	}
	_ = json.Unmarshal([]byte(codes), &rules.AllowedCountryCodes)
	if rules.AllowedCountryCodes == nil {
		rules.AllowedCountryCodes = []string{}
	}
	_ = json.Unmarshal([]byte(dial), &rules.DialCountryCodes)
	if rules.DialCountryCodes == nil {
		rules.DialCountryCodes = []string{}
	}
	rules.BlockPremium = premium != 0
	return rules, nil
}

func normalizeForwardRules(rules forwardRules) (forwardRules, error) {
	var err error
	if rules.AllowedCountryCodes, err = normalizeCallingCodes(rules.AllowedCountryCodes); err != nil {
		return rules, err
	}
	if rules.DialCountryCodes, err = normalizeCallingCodes(rules.DialCountryCodes); err != nil {
		return rules, err
	}
	if len(rules.DialCountryCodes) == 1 && rules.DialCountryCodes[0] == forwardAnyCountry {
		rules.DialCountryCodes = []string{} // any country is the empty list
	}
	return rules, nil
}

func normalizeCallingCodes(list []string) ([]string, error) {
	seen := map[string]bool{}
	codes := []string{}
	for _, raw := range list {
		code := strings.TrimPrefix(strings.TrimSpace(raw), "+")
		if code == "" {
			continue
		}
		if code == forwardAnyCountry {
			return []string{forwardAnyCountry}, nil
		}
		if got := callingCode("+" + code + "000000000"); got != code {
			return list, fmt.Errorf("%q is not a country calling code", raw)
		}
		if !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	if len(codes) > 60 {
		return list, errors.New("at most 60 country calling codes")
	}
	sort.Strings(codes)
	return codes, nil
}

func (a *App) saveForwardRules(project string, rules forwardRules) (forwardRules, error) {
	rules, err := normalizeForwardRules(rules)
	if err != nil {
		return rules, err
	}
	codes, _ := json.Marshal(rules.AllowedCountryCodes)
	dial, _ := json.Marshal(rules.DialCountryCodes)
	premium := 0
	if rules.BlockPremium {
		premium = 1
	}
	_, err = a.db().db.Exec(`INSERT INTO forwarding_rules(project_id,allowed_country_codes,block_premium,dial_country_codes,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(project_id) DO UPDATE SET allowed_country_codes=excluded.allowed_country_codes,block_premium=excluded.block_premium,dial_country_codes=excluded.dial_country_codes,updated_at=excluded.updated_at`,
		project, string(codes), premium, string(dial), ringTime(time.Now()))
	return rules, err
}

// projectLineNumbers are the project's own numbers.
func (a *App) projectLineNumbers(project string) ([]string, error) {
	rows, err := a.db().db.Query(`SELECT phone_number FROM inbound_routes WHERE project_id=?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	numbers := []string{}
	for rows.Next() {
		var n string
		if err = rows.Scan(&n); err != nil {
			return nil, err
		}
		if n = strings.TrimSpace(n); n != "" {
			numbers = append(numbers, n)
		}
	}
	return numbers, rows.Err()
}

// forwardAllowedCodes are the calling codes the project may forward to: its
// list, or the countries of its own numbers when the list is empty.
func (a *App) forwardAllowedCodes(project string, rules forwardRules, lines []string) []string {
	if len(rules.AllowedCountryCodes) > 0 {
		return rules.AllowedCountryCodes
	}
	seen := map[string]bool{}
	codes := []string{}
	for _, n := range lines {
		if code := callingCode(n); code != "" && !seen[code] {
			seen[code] = true
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	return codes
}

// checkForwardTarget applies the project's rules to an outside number. line is
// the number the caller dialed, when known. SIP addresses carry no country, so
// only phone numbers are checked.
func (a *App) checkForwardTarget(project, kind, configJSON, line string) error {
	if kind != "pstn" {
		return nil
	}
	var config map[string]any
	_ = json.Unmarshal([]byte(configJSON), &config)
	to := routingConfigString(config, "phone_number")
	if !validE164(to) {
		return &forwardRefusal{Code: "invalid_number", Message: "the outside number must be in international format, for example +33612345678"}
	}
	rules, err := a.forwardRules(project)
	if err != nil {
		return err
	}
	lines, err := a.projectLineNumbers(project)
	if err != nil {
		return err
	}
	if line != "" {
		lines = append(lines, line)
	}
	for _, own := range lines {
		if own == to {
			return &forwardRefusal{Code: "own_number", Message: to + " is one of this project's own numbers; forwarding to it would loop"}
		}
	}
	if rules.BlockPremium {
		if label := premiumRange(to); label != "" {
			return &forwardRefusal{Code: "premium_number", Message: to + " is in a premium-rate range (" + label + "); forwarding to it is blocked by the project's forwarding rules"}
		}
	}
	code := callingCode(to)
	allowed := a.forwardAllowedCodes(project, rules, lines)
	if len(allowed) == 0 {
		// A project with no number yet has no country to compare with.
		return nil
	}
	for _, c := range allowed {
		if c == code || c == forwardAnyCountry {
			return nil
		}
	}
	return &forwardRefusal{Code: "country_not_allowed", Message: "forwarding to +" + code + " numbers is not allowed in this project; add +" + code + " to the allowed countries in the forwarding rules"}
}

// twoDigitCallingCodes are the country calling codes of two digits. Codes 1
// and 7 have one digit; every other code has three.
var twoDigitCallingCodes = map[string]bool{
	"20": true, "27": true, "30": true, "31": true, "32": true, "33": true, "34": true, "36": true, "39": true,
	"40": true, "41": true, "43": true, "44": true, "45": true, "46": true, "47": true, "48": true, "49": true,
	"51": true, "52": true, "53": true, "54": true, "55": true, "56": true, "57": true, "58": true,
	"60": true, "61": true, "62": true, "63": true, "64": true, "65": true, "66": true,
	"81": true, "82": true, "84": true, "86": true,
	"90": true, "91": true, "92": true, "93": true, "94": true, "95": true, "98": true,
}

// callingCode is the country calling code of an international number, without
// the plus sign, or "" when the number is not international.
func callingCode(number string) string {
	if len(number) < 5 || number[0] != '+' {
		return ""
	}
	digits := number[1:]
	for _, r := range digits[:3] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	if digits[0] == '1' || digits[0] == '7' {
		return digits[:1]
	}
	if twoDigitCallingCodes[digits[:2]] {
		return digits[:2]
	}
	return digits[:3]
}

// premiumRanges are known premium-rate, shared-revenue and satellite ranges.
// The list covers common ranges only; the allowed-country list is the main
// guard.
var premiumRanges = []struct{ prefix, label string }{
	{"+1900", "US and Canada 900"}, {"+1976", "US and Canada 976"},
	{"+3381", "France 081"}, {"+3382", "France 082"}, {"+3389", "France 089"},
	{"+4470", "UK personal numbers"}, {"+4484", "UK 084"}, {"+4487", "UK 087"}, {"+449", "UK 09"},
	{"+49900", "Germany 0900"}, {"+49137", "Germany 0137"}, {"+49180", "Germany 0180"},
	{"+34803", "Spain 803"}, {"+34806", "Spain 806"}, {"+34807", "Spain 807"}, {"+34905", "Spain 905"},
	{"+39892", "Italy 892"}, {"+39894", "Italy 894"}, {"+39895", "Italy 895"}, {"+39899", "Italy 899"}, {"+39144", "Italy 144"}, {"+39166", "Italy 166"},
	{"+3270", "Belgium 070"}, {"+3290", "Belgium 090"},
	{"+3190", "Netherlands 090"},
	{"+4190", "Switzerland 090"},
	{"+43900", "Austria 0900"}, {"+43901", "Austria 0901"}, {"+43930", "Austria 0930"}, {"+43931", "Austria 0931"}, {"+43939", "Austria 0939"},
	{irelandPremiumPrefix, "Ireland 15"},
	{"+4870", "Poland 70"},
	{"+46900", "Sweden 0900"}, {"+46939", "Sweden 0939"}, {"+46944", "Sweden 0944"},
	{"+4590", "Denmark 90"},
	{"+61190", "Australia 190"},
	{"+870", "Inmarsat"}, {"+878", "personal numbers"}, {"+881", "satellite"}, {"+882", "international networks"}, {"+883", "international networks"}, {"+979", "international premium rate"},
}

// Dublin numbers starting with 5 share the prefix of Ireland's 15xx numbers and
// are shorter: +353 1 5xx xxxx against +353 15xx xxx xxx.
const (
	irelandPremiumPrefix = "+35315"
	irelandPremiumLength = len("+3531550123456")
)

func premiumRange(number string) string {
	for _, r := range premiumRanges {
		if r.prefix == irelandPremiumPrefix && len(number) < irelandPremiumLength {
			continue
		}
		if strings.HasPrefix(number, r.prefix) {
			return r.label
		}
	}
	return ""
}

// ─── Calls at once ─────────────────────────────────────────────────────────

// forwardBusyTx counts the other calls that ring or hold an outside number
// right now: live offers, and outside legs that are placed, ringing or
// connected. It runs in the transaction that activates an offer, so two
// callers cannot both take the last free slot.
func forwardBusyTx(tx *sql.Tx, project, destination, callID string, now time.Time) (int, error) {
	var count int
	err := tx.QueryRow(`SELECT COUNT(*) FROM (
			SELECT call_id FROM call_offers WHERE project_id=? AND status='offered' AND expires_at>? AND destination_id=? AND call_id<>?
			UNION
			SELECT call_id FROM call_legs WHERE project_id=? AND destination_id=? AND call_id<>? AND status IN ('placing','ringing','connected'))`,
		project, ringTime(now), destination, callID, project, destination, callID).Scan(&count)
	return count, err
}

// ─── Reports ───────────────────────────────────────────────────────────────

// attachForwarded adds, to each call an outside number answered, who answered
// it. It reads nothing when no call in the list was forwarded.
func (a *App) attachForwarded(project string, rows []callRow, out []map[string]any) {
	ids := []any{project}
	index := map[string]int{}
	for i := range rows {
		if rows[i].PeerKind == peerKindExternal && rows[i].RoutingDestinationID != "" && i < len(out) {
			index[rows[i].ID] = i
			ids = append(ids, rows[i].ID)
		}
	}
	if len(index) == 0 {
		return
	}
	result, err := a.readDB().db.Query(`SELECT l.call_id,l.destination_id,COALESCE(d.name,''),COALESCE(d.kind,l.kind),l.started_at,l.answered_at,l.ended_at,l.shown_number,l.transfer_id
		FROM call_legs l INDEXED BY idx_call_legs_call LEFT JOIN routing_destinations d ON d.id=l.destination_id AND d.project_id=l.project_id
		WHERE l.project_id=? AND l.call_id IN (`+phonePlaceholders(len(ids)-1)+`) AND l.answered_at<>'' ORDER BY l.answered_at`, ids...)
	if err != nil {
		return
	}
	defer result.Close()
	for result.Next() {
		var call, destination, name, kind, started, answered, ended, shown, transfer string
		if err = result.Scan(&call, &destination, &name, &kind, &started, &answered, &ended, &shown, &transfer); err != nil {
			return
		}
		i, ok := index[call]
		if !ok || rows[i].RoutingDestinationID != destination {
			continue
		}
		info := map[string]any{"destination_id": destination, "name": name, "kind": kind, "answered_at": answered}
		if from, e := time.Parse(time.RFC3339Nano, started); e == nil {
			if to, e := time.Parse(time.RFC3339Nano, answered); e == nil {
				info["ring_seconds"] = max(0, int(to.Sub(from).Seconds()))
			}
		}
		if ended != "" {
			info["ended_at"] = ended
		}
		if shown != "" {
			info["shown_number"] = shown
		}
		if transfer != "" {
			info["transfer_id"] = transfer
		}
		out[i]["forwarded_to"] = info
	}
}

// forwardUsageRow is what one outside number took in a period.
type forwardUsageRow struct {
	DestinationID string  `json:"destination_id"`
	Name          string  `json:"name"`
	Kind          string  `json:"kind"`
	Rings         int     `json:"rings"`    // outside calls placed to it
	Answered      int     `json:"answered"` // of those, answered
	Seconds       float64 `json:"seconds"`  // talk time of the answered calls that ended
}

// forwardUsage reports, per outside number, the outside calls placed in a
// period (RFC 3339, default the last 24 hours, at most 93 days). Every
// outside number is listed, so one that took nothing shows as zero.
func (a *App) forwardUsage(project, fromRaw, toRaw string) (map[string]any, error) {
	to := time.Now().UTC()
	from := to.Add(-24 * time.Hour)
	if fromRaw != "" {
		parsed, err := time.Parse(time.RFC3339, fromRaw)
		if err != nil {
			return nil, errors.New("from must be an RFC 3339 time")
		}
		from = parsed.UTC()
	}
	if toRaw != "" {
		parsed, err := time.Parse(time.RFC3339, toRaw)
		if err != nil {
			return nil, errors.New("to must be an RFC 3339 time")
		}
		to = parsed.UTC()
	}
	if !from.Before(to) || to.Sub(from) > 93*24*time.Hour {
		return nil, errors.New("the range must be positive and at most 93 days")
	}
	destinations, err := a.listRoutingDestinations(project)
	if err != nil {
		return nil, err
	}
	byID := map[string]*forwardUsageRow{}
	order := []*forwardUsageRow{}
	for _, d := range destinations {
		if d.Kind == "pstn" || d.Kind == "sip" {
			row := &forwardUsageRow{DestinationID: d.ID, Name: d.Name, Kind: d.Kind}
			byID[d.ID] = row
			order = append(order, row)
		}
	}
	// A leg that rang again after a refused caller number is one ring.
	rows, err := a.db().db.Query(`SELECT destination_id,COUNT(*),SUM(CASE WHEN answered_at<>'' THEN 1 ELSE 0 END),
		SUM(CASE WHEN answered_at<>'' AND ended_at<>'' THEN MAX(0,(julianday(ended_at)-julianday(answered_at))*86400.0) ELSE 0 END)
		FROM call_legs INDEXED BY idx_call_legs_started WHERE project_id=? AND started_at>=? AND started_at<? AND kind IN ('pstn','sip') AND error_message<>?
		GROUP BY destination_id`, project, ringTime(from), ringTime(to), forwardCallerIDRefused)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var rings, answered int
		var seconds float64
		if err = rows.Scan(&id, &rings, &answered, &seconds); err != nil {
			return nil, err
		}
		row := byID[id]
		if row == nil {
			// The number was deleted since; its calls still count.
			row = &forwardUsageRow{DestinationID: id, Name: id}
			order = append(order, row)
		}
		row.Rings, row.Answered, row.Seconds = rings, answered, math.Round(seconds)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339), "numbers": order}, nil
}

// ─── Operator surface ──────────────────────────────────────────────────────

func (a *App) forwardRulesPublic(project string) (map[string]any, error) {
	rules, err := a.forwardRules(project)
	if err != nil {
		return nil, err
	}
	lines, err := a.projectLineNumbers(project)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"allowed_country_codes":   rules.AllowedCountryCodes,
		"block_premium":           rules.BlockPremium,
		"dial_country_codes":      rules.DialCountryCodes,
		"effective_country_codes": a.forwardAllowedCodes(project, rules, lines),
	}, nil
}

// handleForwardingRouting serves /routing/forwarding (GET) and
// /routing/forwarding/save (POST).
func (a *App) handleForwardingRouting(w http.ResponseWriter, r *http.Request, project, path string) {
	switch {
	case r.Method == http.MethodGet && path == "forwarding/usage":
		usage, err := a.forwardUsage(project, r.URL.Query().Get("from"), r.URL.Query().Get("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, usage)
		return
	case r.Method == http.MethodGet && path == "forwarding":
	case r.Method == http.MethodPost && path == "forwarding/save":
		var body forwardRules
		body.BlockPremium = true
		if err := decodeJSONBody(r, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if body.DialCountryCodes == nil {
			// A client that does not know this rule must not clear it.
			current, err := a.forwardRules(project)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			body.DialCountryCodes = current.DialCountryCodes
		}
		if _, err := a.saveForwardRules(project, body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	default:
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	public, err := a.forwardRulesPublic(project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, public)
}

func (a *App) toolForwardingRulesGet(_ context.Context, ctx *sdk.AppCtx, _ map[string]any) (any, error) {
	project := ctx.CurrentProject()
	if project == "" {
		return mcpError("project context required"), nil
	}
	public, err := a.forwardRulesPublic(project)
	if err != nil {
		return mcpError("forwarding rules: " + err.Error()), nil
	}
	return public, nil
}

func (a *App) toolForwardingUsage(_ context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	project := ctx.CurrentProject()
	if project == "" {
		return mcpError("project context required"), nil
	}
	from, _ := args["from"].(string)
	to, _ := args["to"].(string)
	usage, err := a.forwardUsage(project, strings.TrimSpace(from), strings.TrimSpace(to))
	if err != nil {
		return mcpError("forwarding usage: " + err.Error()), nil
	}
	return usage, nil
}

func (a *App) toolForwardingRulesSet(callerCtx context.Context, ctx *sdk.AppCtx, args map[string]any) (any, error) {
	project := ctx.CurrentProject()
	if project == "" {
		return mcpError("project context required"), nil
	}
	rules, err := a.forwardRules(project)
	if err != nil {
		return mcpError("forwarding rules: " + err.Error()), nil
	}
	previous := rules
	for name, codes := range map[string]*[]string{"allowed_country_codes": &rules.AllowedCountryCodes, "dial_country_codes": &rules.DialCountryCodes} {
		raw, ok := args[name]
		if !ok {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return mcpError(name + " must be a list of calling codes, for example [\"33\",\"32\"]"), nil
		}
		*codes = []string{}
		for _, item := range list {
			*codes = append(*codes, strings.TrimSpace(fmt.Sprint(item)))
		}
	}
	if raw, ok := args["block_premium"]; ok {
		flag, ok := raw.(bool)
		if !ok {
			return mcpError("block_premium must be true or false"), nil
		}
		rules.BlockPremium = flag
	}
	if rules, err = normalizeForwardRules(rules); err != nil {
		return mcpError("forwarding rules: " + err.Error()), nil
	}
	if callerAgentID(callerCtx) != 0 {
		lines, err := a.projectLineNumbers(project)
		if err != nil {
			return mcpError("forwarding rules: " + err.Error()), nil
		}
		if a.rulesLoosened(project, previous, rules, lines) {
			return mcpError(agentLoosensRules), nil
		}
	}
	if _, err = a.saveForwardRules(project, rules); err != nil {
		return mcpError("forwarding rules: " + err.Error()), nil
	}
	public, err := a.forwardRulesPublic(project)
	if err != nil {
		return mcpError("forwarding rules: " + err.Error()), nil
	}
	return public, nil
}

// validateForwardForRoute is the publish-time check of an outside number on a
// route: the project's rules, the line's ability to place outside calls, and
// speech for an announcement.
func (a *App) validateForwardForRoute(project string, dest *routingDestinationRow, route *routeRow) []string {
	errs := []string{}
	if err := a.checkForwardTarget(project, dest.Kind, dest.ConfigJSON, route.PhoneNumber); err != nil {
		errs = append(errs, fmt.Sprintf("outside number %q: %s", dest.Name, err.Error()))
	}
	if route.CarrierSlug == "telnyx" {
		if _, err := telnyxForwardConnection(route); err != nil {
			errs = append(errs, fmt.Sprintf("%s cannot call outside numbers yet: %s", route.PhoneNumber, err))
		}
	}
	settings, _, err := readForwardSettings(dest.ConfigJSON)
	if err != nil {
		return append(errs, fmt.Sprintf("outside number %q: %s", dest.Name, err.Error()))
	}
	// An accept key alone falls back to tones; a spoken message needs speech.
	if settings.Announcement != "" {
		media, err := a.localMediaSettingsForCall(project, route.ID, "inbound", route.CarrierConnectionID, route.PhoneNumber)
		if err != nil || media.SpeechTool == "" || globalCtx == nil || globalCtx.WithProject(project).IntegrationFor("speech") == nil {
			errs = append(errs, fmt.Sprintf("outside number %q speaks a message, which needs a speech integration on %s", dest.Name, route.PhoneNumber))
		}
	}
	return errs
}
