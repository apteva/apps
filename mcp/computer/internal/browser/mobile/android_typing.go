package mobile

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Some Android editors expose a space for each line break. Only accept that
// substitution at a requested LF, never for account labels or arbitrary spaces.
func (n androidNode) matchesValue(expected string) bool {
	if n.value == expected {
		return true
	}
	if !n.multiline || !androidEditableClass(n.kind) || len(n.value) != len(expected) {
		return false
	}
	for i := 0; i < len(expected); i++ {
		if n.value[i] != expected[i] && !(expected[i] == '\n' && n.value[i] == ' ') {
			return false
		}
	}
	return true
}

const (
	androidPieceBytes  = 40
	androidPiecePause  = time.Second
	androidPrefixStall = 1500 * time.Millisecond
	androidMaxCatchUps = 2
)

// Input was validated as ASCII. Preserve every space, including at the split.
func nextAndroidPiece(remaining string) string {
	if remaining[0] == '\n' {
		return "\n"
	}
	line, _, _ := strings.Cut(remaining, "\n")
	if len(line) <= androidPieceBytes {
		return line
	}
	if space := strings.LastIndexByte(line[:androidPieceBytes], ' '); space >= 0 {
		return line[:space+1]
	}
	return line[:androidPieceBytes]
}

// Return the length of the full value or a stable partial prefix, and -1
// on uncertainty. Never infer dropped input from an unchanged pre-write
// field. That would replay a whole piece or send Enter twice.
func (c *Computer) waitAndroidPiece(expected string, pieceStart, sentFrom int, readField func() (androidNode, error)) int {
	if c.sleep(androidPiecePause) != nil {
		return -1
	}
	timeout := 5*time.Second + time.Duration(len(expected)-sentFrom)*time.Second/100
	ctx, cancel := context.WithTimeout(c.ctx(), timeout)
	defer cancel()
	defer c.BindRequest(ctx)()
	seen := sentFrom
	var stableSince time.Time
	for ctx.Err() == nil {
		field, err := readField()
		if err != nil || ctx.Err() != nil {
			return -1
		}
		n := len(field.value)
		if n < seen || n > len(expected) || !field.matchesValue(expected[:n]) {
			return -1
		}
		if n == len(expected) {
			return n
		}
		if n > seen || stableSince.IsZero() {
			seen, stableSince = n, time.Now()
		} else if n > pieceStart && time.Since(stableSince) >= androidPrefixStall {
			return n
		}
		if c.sleep(300*time.Millisecond) != nil {
			return -1
		}
	}
	return -1
}

func (c *Computer) typeAndroidPiece(expected string, start int, readField func() (androidNode, error)) bool {
	from := start
	for attempt := 0; attempt <= androidMaxCatchUps; attempt++ {
		if c.ctx().Err() != nil {
			return false
		}
		args := map[string]any{"session_id": c.lease.ID}
		if remaining := expected[from:]; remaining == "\n" {
			args["action"], args["key"] = "key", "enter"
		} else {
			args["action"], args["text"] = "text", remaining
		}
		// A failed dispatch might still have reached the device.
		var out any
		if err := c.invoke(c.ctx(), "mobile_action", args, &out); err != nil {
			return false
		}
		from = c.waitAndroidPiece(expected, start, from, readField)
		if from < 0 {
			return false
		}
		if from == len(expected) {
			return true
		}
	}
	return false
}

func (c *Computer) typeAndroidText(text string, readField func() (androidNode, error)) error {
	for confirmed := 0; confirmed < len(text); {
		end := confirmed + len(nextAndroidPiece(text[confirmed:]))
		if !c.typeAndroidPiece(text[:end], confirmed, readField) {
			return fmt.Errorf("native typing was interrupted after %d of %d bytes; inspect before retrying", confirmed, len(text))
		}
		confirmed = end
	}
	return nil
}
