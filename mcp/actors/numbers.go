package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// parseActorNumber reads the first number in raw. It accepts a decimal comma
// or point, and thousands grouped by comma, point or any Unicode space. One
// comma followed by exactly three digits is grouping ("1,234" is 1234); one
// point stays a decimal ("1.234" is 1.234). Inconsistent grouping is an error
// rather than a guess.
func parseActorNumber(raw string) (float64, error) {
	token := firstNumberToken(raw)
	if token == "" {
		return 0, fmt.Errorf("%q contains no number", raw)
	}
	sign := ""
	if token[0] == '+' || token[0] == '-' {
		sign, token = token[:1], token[1:]
	}
	commas, dots := strings.Count(token, ","), strings.Count(token, ".")
	group, decimal := "", ""
	switch {
	case commas > 0 && dots > 0:
		group, decimal = ",", "."
		if strings.LastIndex(token, ",") > strings.LastIndex(token, ".") {
			group, decimal = ".", ","
		}
	case commas > 1:
		group = ","
	case dots > 1:
		group = "."
	case dots == 1:
		decimal = "."
	case commas == 1:
		at := strings.Index(token, ",")
		whole := token[:at]
		if len(token)-at-1 == 3 && !strings.Contains(whole, " ") && len(whole) <= 3 && whole[0] != '0' {
			group = ","
		} else {
			decimal = ","
		}
	}
	whole, fraction := token, ""
	if decimal != "" {
		at := strings.Index(token, decimal)
		whole, fraction = token[:at], token[at+1:]
		if strings.ContainsAny(fraction, "., ") {
			return 0, fmt.Errorf("%q has invalid number grouping", raw)
		}
	}
	for _, separator := range []string{group, " "} {
		if separator == "" || !strings.Contains(whole, separator) {
			continue
		}
		parts := strings.Split(whole, separator)
		for i, part := range parts {
			if (i == 0 && (len(part) < 1 || len(part) > 3)) || (i > 0 && len(part) != 3) {
				return 0, fmt.Errorf("%q has invalid number grouping", raw)
			}
		}
		whole = strings.Join(parts, "")
	}
	text := sign + whole
	if fraction != "" {
		text += "." + fraction
	}
	n, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number: %w", raw, err)
	}
	return n, nil
}

// firstNumberToken returns the first run of digits with the separators that
// belong to it. A comma or point must be followed by a digit, and a space
// only joins groups of exactly three digits, so "10. Item", "1, 2" and
// "10 20" all end at the first number. Every space is returned as ' '.
func firstNumberToken(raw string) string {
	runes := []rune(raw)
	digit := func(i int) bool { return i >= 0 && i < len(runes) && runes[i] >= '0' && runes[i] <= '9' }
	start := 0
	for start < len(runes) && !digit(start) {
		start++
	}
	if start == len(runes) {
		return ""
	}
	var out strings.Builder
	if start > 0 && (runes[start-1] == '-' || runes[start-1] == '+') {
		out.WriteRune(runes[start-1])
	}
	for i := start; i < len(runes); i++ {
		r := runes[i]
		switch {
		case digit(i):
			out.WriteRune(r)
		case (r == ',' || r == '.') && digit(i+1):
			out.WriteRune(r)
		case (r == '\t' || unicode.Is(unicode.Zs, r)) && digit(i+1) && digit(i+2) && digit(i+3) && !digit(i+4):
			out.WriteByte(' ')
		default:
			return out.String()
		}
	}
	return out.String()
}
