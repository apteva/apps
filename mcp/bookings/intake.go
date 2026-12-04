package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
)

// Intake questions: a booking type's intake_schema is a JSON array of
// intakeQuestion. The public booking page renders them and
// bookings_create checks the answers. "notes" is the page's built-in
// free-text field; a question with key "notes" replaces it.

type intakeQuestion struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Required    bool     `json:"required,omitempty"`
	Options     []string `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
}

const (
	maxIntakeQuestions   = 20
	maxIntakeAnswerChars = 4000
)

var (
	intakeKeyRe       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	intakeTypes       = []string{"text", "textarea", "email", "url", "phone", "select"}
	reservedIntakeKey = map[string]bool{"invitee_name": true, "invitee_email": true, "invitee_phone": true, "invitee_timezone": true, "start_at": true}
	emailLanguages    = []string{"en", "fr"}
)

// parseIntakeSchema validates a schema being written. An empty string or
// "null" means no questions.
func parseIntakeSchema(raw string) ([]intakeQuestion, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || raw == "{}" {
		return []intakeQuestion{}, nil
	}
	var questions []intakeQuestion
	if err := json.Unmarshal([]byte(raw), &questions); err != nil {
		return nil, errors.New("intake_schema must be an array of {key, label, type, required?, options?, placeholder?}")
	}
	if len(questions) > maxIntakeQuestions {
		return nil, fmt.Errorf("intake_schema must have at most %d questions", maxIntakeQuestions)
	}
	seen := map[string]bool{}
	for i := range questions {
		q := &questions[i]
		q.Key = strings.TrimSpace(q.Key)
		q.Label = strings.TrimSpace(q.Label)
		q.Type = strings.TrimSpace(q.Type)
		if q.Type == "" {
			q.Type = "text"
		}
		if !intakeKeyRe.MatchString(q.Key) || reservedIntakeKey[q.Key] {
			return nil, fmt.Errorf("intake_schema[%d].key must be lowercase letters, digits or _ (max 40, starting with a letter) and not a reserved field", i)
		}
		if seen[q.Key] {
			return nil, fmt.Errorf("intake_schema key %q is used twice", q.Key)
		}
		seen[q.Key] = true
		if q.Label == "" || len(q.Label) > 200 {
			return nil, fmt.Errorf("intake_schema[%d].label is required and must be at most 200 characters", i)
		}
		if !containsString(intakeTypes, q.Type) {
			return nil, fmt.Errorf("intake_schema[%d].type must be one of %s", i, strings.Join(intakeTypes, ", "))
		}
		if len(q.Placeholder) > 200 {
			return nil, fmt.Errorf("intake_schema[%d].placeholder must be at most 200 characters", i)
		}
		if q.Type == "select" {
			if len(q.Options) == 0 || len(q.Options) > 50 {
				return nil, fmt.Errorf("intake_schema[%d] is a select and needs 1 to 50 options", i)
			}
			for j, option := range q.Options {
				option = strings.TrimSpace(option)
				if option == "" || len(option) > 200 {
					return nil, fmt.Errorf("intake_schema[%d].options[%d] must be 1 to 200 characters", i, j)
				}
				q.Options[j] = option
			}
		} else {
			q.Options = nil
		}
	}
	return questions, nil
}

// normalizedIntakeSchema validates a schema being written and returns it
// re-encoded with trimmed fields.
func normalizedIntakeSchema(raw string) (string, error) {
	questions, err := parseIntakeSchema(raw)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(questions)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// intakeQuestionsFor returns a stored schema's questions for rendering and
// answer checks. Schemas written before v0.5 had no defined shape, so
// anything that does not validate is treated as no questions.
func intakeQuestionsFor(bt *BookingType) []intakeQuestion {
	if bt == nil {
		return nil
	}
	questions, err := parseIntakeSchema(string(bt.IntakeSchema))
	if err != nil {
		return nil
	}
	return questions
}

// validateIntakeAnswers checks answers against the booking type's
// questions and returns the cleaned answers JSON. Keys the schema does not
// define are kept as given (tools may pass their own context).
func validateIntakeAnswers(bt *BookingType, answersJSON string) (string, error) {
	answers := map[string]any{}
	if strings.TrimSpace(answersJSON) != "" && strings.TrimSpace(answersJSON) != "null" {
		if err := json.Unmarshal([]byte(answersJSON), &answers); err != nil {
			return "", errors.New("intake_answers must be an object")
		}
	}
	for _, q := range intakeQuestionsFor(bt) {
		raw, present := answers[q.Key]
		value := ""
		if present && raw != nil {
			s, ok := raw.(string)
			if !ok {
				return "", fmt.Errorf("%s: answer must be text", q.Label)
			}
			value = strings.TrimSpace(s)
		}
		if value == "" {
			if q.Required {
				return "", fmt.Errorf("%s is required", q.Label)
			}
			delete(answers, q.Key)
			continue
		}
		if len(value) > maxIntakeAnswerChars {
			return "", fmt.Errorf("%s must be at most %d characters", q.Label, maxIntakeAnswerChars)
		}
		switch q.Type {
		case "email":
			if _, err := mail.ParseAddress(value); err != nil || strings.ContainsAny(value, "<> ") {
				return "", fmt.Errorf("%s must be a valid email address", q.Label)
			}
		case "url":
			if !strings.Contains(value, "://") {
				value = "https://" + value
			}
			u, err := url.Parse(value)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.Contains(u.Host, ".") {
				return "", fmt.Errorf("%s must be a valid web address", q.Label)
			}
		case "select":
			if !containsString(q.Options, value) {
				return "", fmt.Errorf("%s must be one of the listed options", q.Label)
			}
		case "text", "phone":
			if strings.ContainsAny(value, "\r\n") {
				value = strings.Join(strings.Fields(value), " ")
			}
		}
		answers[q.Key] = value
	}
	out, err := json.Marshal(answers)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// emailSettings holds a booking type's invitee-email settings while they
// are validated for a write.
type emailSettings struct {
	Sender, FromName, ReplyTo, Language string
}

func validateEmailSettings(s emailSettings) error {
	if s.Sender != "" {
		if err := plainEmail(s.Sender); err != nil {
			return fmt.Errorf("email_sender: %w", err)
		}
	}
	if s.ReplyTo != "" {
		if err := plainEmail(s.ReplyTo); err != nil {
			return fmt.Errorf("email_reply_to: %w", err)
		}
	}
	if len(s.FromName) > 120 || strings.ContainsAny(s.FromName, "\r\n<>\"") {
		return errors.New("email_from_name must be at most 120 characters, without line breaks, quotes or angle brackets")
	}
	if !containsString(emailLanguages, s.Language) {
		return fmt.Errorf("email_language must be one of %s", strings.Join(emailLanguages, ", "))
	}
	return nil
}

func plainEmail(value string) error {
	if len(value) > 320 || strings.ContainsAny(value, "<> \r\n") {
		return errors.New("must be a plain email address")
	}
	addr, err := mail.ParseAddress(value)
	if err != nil || addr.Address != value {
		return errors.New("must be a plain email address")
	}
	return nil
}

// intakeFieldsHTML renders the booking page's question fields. Without a
// "notes" question the page keeps its built-in optional Notes field.
func intakeFieldsHTML(questions []intakeQuestion) string {
	var b strings.Builder
	hasNotes := false
	for _, q := range questions {
		if q.Key == "notes" {
			hasNotes = true
		}
		label := html.EscapeString(q.Label)
		common := ` name="q_` + q.Key + `" data-intake="` + q.Key + `"`
		if q.Required {
			common += ` required`
			label += ` <span aria-hidden="true">*</span>`
		}
		if q.Placeholder != "" && q.Type != "select" {
			common += ` placeholder="` + html.EscapeString(q.Placeholder) + `"`
		}
		b.WriteString(`<label>` + label)
		switch q.Type {
		case "textarea":
			b.WriteString(`<textarea` + common + ` maxlength="4000" rows="3"></textarea>`)
		case "select":
			b.WriteString(`<select` + common + `><option value="">—</option>`)
			for _, option := range q.Options {
				o := html.EscapeString(option)
				b.WriteString(`<option value="` + o + `">` + o + `</option>`)
			}
			b.WriteString(`</select>`)
		default:
			inputType := map[string]string{"email": "email", "phone": "tel", "url": "text"}[q.Type]
			if inputType == "" {
				inputType = "text"
			}
			extra := ""
			switch q.Type {
			case "url":
				extra = ` inputmode="url" autocomplete="url"`
			case "email":
				extra = ` autocomplete="email"`
			case "phone":
				extra = ` autocomplete="tel"`
			}
			b.WriteString(`<input type="` + inputType + `"` + common + extra + ` maxlength="4000">`)
		}
		b.WriteString(`</label>`)
	}
	if !hasNotes {
		b.WriteString(`<label>Notes<textarea name="notes" data-intake="notes" maxlength="4000" rows="3"></textarea></label>`)
	}
	return b.String()
}
