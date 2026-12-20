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

// Input was validated as ASCII. Preserve every space, including at the split.
func nextAndroidPiece(remaining string) string {
	if remaining[0] == '\n' {
		return "\n"
	}
	line, _, _ := strings.Cut(remaining, "\n")
	if len(line) <= 256 {
		return line
	}
	if space := strings.LastIndexByte(line[:256], ' '); space >= 0 {
		return line[:space+1]
	}
	return line[:256]
}

// Android may return the old value or a partially rendered piece. Poll only
// the guarded read, with a deadline that also bounds a slow UI source request.
func (c *Computer) waitAndroidPiece(expected string, pieceBytes int, readField func() (androidNode, error)) bool {
	timeout := 5*time.Second + time.Duration(pieceBytes)*time.Second/100
	ctx, cancel := context.WithTimeout(c.ctx(), timeout)
	defer cancel()
	defer c.BindRequest(ctx)()
	for ctx.Err() == nil {
		field, err := readField()
		if err != nil || ctx.Err() != nil {
			return false
		}
		n := len(field.value)
		if n > len(expected) || !field.matchesValue(expected[:n]) {
			return false
		}
		if n == len(expected) {
			return true
		}
		if c.sleep(300*time.Millisecond) != nil {
			return false
		}
	}
	return false
}

func (c *Computer) typeAndroidText(text string, readField func() (androidNode, error)) error {
	// Only advance after readback. A failed dispatch may still have reached
	// the device, so never retry or expose draft contents in an error.
	for confirmed := 0; confirmed < len(text); {
		piece := nextAndroidPiece(text[confirmed:])
		args := map[string]any{"session_id": c.lease.ID}
		if piece == "\n" {
			args["action"], args["key"] = "key", "enter"
		} else {
			args["action"], args["text"] = "text", piece
		}
		end := confirmed + len(piece)
		var out any
		err := c.ctx().Err()
		if err == nil {
			err = c.invoke(c.ctx(), "mobile_action", args, &out)
		}
		if err != nil || !c.waitAndroidPiece(text[:end], len(piece), readField) {
			return fmt.Errorf("native typing was interrupted after %d of %d bytes; inspect before retrying", confirmed, len(text))
		}
		confirmed = end
	}
	return nil
}
