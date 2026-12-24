package main

import (
	"bytes"
	"strings"
)

const inboundParseErrorHeader = "X-Apteva-Parse-Error"

// parseInboundEml always returns a row to store. One malformed email must never
// stop a mailbox or make SNS retry the same delivery forever. Unusable header
// lines are dropped; if nothing is readable the row still records the delivery.
func parseInboundEml(raw []byte, fallbackMessageID string) *parsedInbound {
	parsed, err := parseRawEml(raw, fallbackMessageID)
	if err == nil {
		return parsed
	}
	reason := err.Error()
	parsed, err = parseRawEml(salvageEml(raw), fallbackMessageID)
	if err != nil {
		parsed = &parsedInbound{MessageID: fallbackMessageID}
	}
	if parsed.Headers == nil {
		parsed.Headers = map[string]string{}
	}
	// With header lines missing, the outermost Received hop is no longer
	// certain, so it is not evidence of who the email was delivered to.
	parsed.EnvelopeRecipients = nil
	delete(parsed.Headers, "Received")
	parsed.Headers[inboundParseErrorHeader] = truncate(strings.ToValidUTF8(reason, "?"), 300)
	if parsed.Subject == "" && parsed.BodyText == "" && parsed.BodyHTML == "" {
		parsed.Subject = "(unreadable email)"
	}
	return parsed
}

// salvageEml keeps only well-formed header fields and the body as it is.
func salvageEml(raw []byte) []byte {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	head, body, _ := bytes.Cut(raw, []byte("\n\n"))
	var out bytes.Buffer
	keeping := false
	for _, line := range bytes.Split(head, []byte("\n")) {
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			if keeping && len(bytes.TrimSpace(line)) > 0 {
				out.Write(line)
				out.WriteString("\r\n")
			}
			continue
		}
		name, _, found := bytes.Cut(line, []byte(":"))
		keeping = found && validHeaderName(name)
		if keeping {
			out.Write(line)
			out.WriteString("\r\n")
		}
	}
	out.WriteString("\r\n")
	out.Write(body)
	return out.Bytes()
}

func validHeaderName(name []byte) bool {
	for _, c := range name {
		if c <= ' ' || c >= 127 {
			return false
		}
	}
	return len(name) > 0
}
