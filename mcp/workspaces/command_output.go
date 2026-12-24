package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/apteva/app-sdk"
)

const commandCursorTailBytes = 256
const maxCommandCursorBytes = 4096
const agentOutputWindowBytes = 64 << 10

// commandCursor identifies how far a caller has read. Digest covers the whole
// visible output at that point; TailBytes is its end, kept as bytes because a
// 256-byte cut can fall inside a character; Total is the runtime's count of
// output bytes, which tells repeated lines apart once old output is dropped.
type commandCursor struct {
	CommandID string `json:"command_id"`
	Length    int    `json:"length"`
	Digest    string `json:"digest"`
	TailBytes []byte `json:"tail_b,omitempty"`
	Total     int    `json:"total,omitempty"`
	// Tail is how cursors from before 0.14.0 carried the end of the output.
	Tail string `json:"tail,omitempty"`
}

func encodeCommandCursor(commandID, output string, total int) string {
	tail := output
	if len(tail) > commandCursorTailBytes {
		tail = tail[len(tail)-commandCursorTailBytes:]
	}
	raw, _ := json.Marshal(commandCursor{
		CommandID: commandID, Length: len(output), Digest: sha256Hex([]byte(output)), TailBytes: []byte(tail), Total: total,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCommandCursor(value, commandID string) (*commandCursor, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > maxCommandCursorBytes {
		return nil, errors.New("cursor is too long")
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, errors.New("invalid command output cursor")
	}
	var cursor commandCursor
	if json.Unmarshal(raw, &cursor) != nil || cursor.CommandID != commandID || cursor.Length < 0 || len(cursor.Digest) != 64 {
		return nil, errors.New("invalid command output cursor")
	}
	if len(cursor.TailBytes) == 0 {
		cursor.TailBytes = []byte(cursor.Tail)
	}
	return &cursor, nil
}

// incrementalCommandOutput returns the output after a cursor. The runtimes
// expose a bounded tail rather than byte offsets, so the cursor's position is
// found again in the new window. gap=true tells the caller that some output
// was missed. When repeated text leaves the position unclear, output is
// repeated rather than dropped.
func incrementalCommandOutput(commandID, output, previous string, truncated bool, total int) (string, string, bool, error) {
	cursor, err := decodeCommandCursor(previous, commandID)
	if err != nil {
		return "", "", false, err
	}
	next := encodeCommandCursor(commandID, output, total)
	if cursor == nil || cursor.Length == 0 {
		return output, next, truncated, nil
	}
	// Nothing was dropped from the start: continue where the caller stopped.
	if cursor.Length <= len(output) && sha256Hex([]byte(output[:cursor.Length])) == cursor.Digest {
		return output[cursor.Length:], next, false, nil
	}
	tail := string(cursor.TailBytes)
	if tail == "" {
		return output, next, true, nil
	}
	expected := 0
	if cursor.Total > 0 && total > cursor.Total {
		expected = len(output) - (total - cursor.Total)
		if expected < 0 {
			return output, next, true, nil // more was produced than is still visible
		}
		// Exact when what comes before that position is what the caller saw.
		if n := min(expected, len(tail)); n > 0 && output[expected-n:expected] == tail[len(tail)-n:] {
			return output[expected:], next, false, nil
		}
	}
	best := -1
	for at := 0; ; {
		i := strings.Index(output[at:], tail)
		if i < 0 {
			break
		}
		end := at + i + len(tail)
		if best < 0 || absInt(end-expected) < absInt(best-expected) {
			best = end
		}
		at += i + 1
	}
	if best < 0 {
		return output, next, true, nil
	}
	return output[best:], next, false, nil
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// trimPartialRune drops an unfinished character at the end of the output of a
// command that is still writing; the next read returns it whole.
func trimPartialRune(s string) string {
	s = strings.TrimSuffix(s, "\uFFFD")
	for cut := 1; cut < utf8.UTFMax && cut <= len(s); cut++ {
		if b := s[len(s)-cut]; utf8.RuneStart(b) {
			if !utf8.FullRuneInString(s[len(s)-cut:]) {
				return s[:len(s)-cut]
			}
			break
		}
	}
	return s
}

func (a *App) commandOutput(app *sdk.AppCtx, command *Command, cursor string) (map[string]any, error) {
	logs, err := a.commandLogs(app, command, 2000)
	if err != nil {
		return nil, err
	}
	visible, _ := logs["logs"].(string)
	truncated, _ := logs["output_truncated"].(bool)
	total, _ := logs["output_bytes"].(int)
	if !commandTerminal(command.Status) {
		visible = trimPartialRune(visible)
	}
	output, next, gap, err := incrementalCommandOutput(command.ID, visible, cursor, truncated, total)
	if err != nil {
		return nil, err
	}
	if len(output) > agentOutputWindowBytes {
		output = output[len(output)-agentOutputWindowBytes:]
		for len(output) > 0 && !utf8.RuneStart(output[0]) {
			output = output[1:]
		}
		truncated, gap = true, true
	}
	return map[string]any{
		"workspace_id": command.WorkspaceID, "command": command,
		"output": output, "cursor": next, "gap": gap,
		"output_bytes": logs["output_bytes"], "output_truncated": truncated,
	}, nil
}

func (a *App) waitCommand(ctx context.Context, app *sdk.AppCtx, command *Command, cursor string, waitMS int) (map[string]any, error) {
	if waitMS < 0 || waitMS > 20000 {
		return nil, errors.New("wait_ms must be between 0 and 20000")
	}
	if _, err := decodeCommandCursor(cursor, command.ID); err != nil {
		return nil, err
	}
	deadline := time.NewTimer(time.Duration(waitMS) * time.Millisecond)
	defer deadline.Stop()
	// Quick at first so short commands return at once, then slower so a long
	// wait does not ask the runtime four times a second.
	pause := 100 * time.Millisecond
	for {
		current, err := a.refreshCommand(app, command)
		if err != nil {
			return nil, err
		}
		command = current
		if commandTerminal(command.Status) || waitMS == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return a.commandOutput(app, command, cursor)
		case <-time.After(pause):
			pause = min(pause*3/2, time.Second)
		}
	}
	return a.commandOutput(app, command, cursor)
}
