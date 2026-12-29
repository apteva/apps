package main

import (
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// Parse an Internet mailbox, not a message header. Preserve envelope quoting
// and local-part case, but use the same ASCII domain for DNS, SMTP and providers.
func parseMailbox(input string) (local, domain string, ok bool) {
	at := strings.LastIndexByte(input, '@')
	if at <= 0 || at > 64 || !utf8.ValidString(input) || strings.IndexFunc(input, unicode.IsControl) != -1 {
		return "", "", false
	}
	local = input[:at]
	domain, err := idna.Lookup.ToASCII(input[at+1:])
	if err != nil || len(local)+1+len(domain) > 254 || !validMailHost(domain) {
		return "", "", false
	}
	// net/mail accepts display names, comments and address lists in some
	// contexts. Only allow a dot-atom or a complete quoted local part here.
	a, err := mail.ParseAddress(local + "@" + domain)
	if err != nil || a.Name != "" || (!strings.HasPrefix(local, `"`) && a.Address != local+"@"+domain) {
		return "", "", false
	}
	if strings.HasPrefix(local, `"`) && (!strings.HasSuffix(local, `"`) || len(local) <= 2) {
		return "", "", false
	}
	return local, domain, true
}

func validMailHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return strings.Trim(host[strings.LastIndexByte(host, '.')+1:], "0123456789") != ""
}
