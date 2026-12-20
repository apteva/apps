package mobile

import (
	"fmt"
	"strings"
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

func (c *Computer) typeAndroidText(text string, verify func(string) error) error {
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
		if err == nil {
			err = verify(text[:end])
		}
		if err != nil {
			return fmt.Errorf("native typing was interrupted after %d of %d bytes; inspect before retrying", confirmed, len(text))
		}
		confirmed = end
	}
	return nil
}
