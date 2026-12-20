package mobile

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Simulate a composer which surfaces its placeholder when empty and may
// flatten line breaks in the accessibility tree. Track every device write.
func runAndroidTyping(t *testing.T, text, mode string) ([]string, error) {
	t.Helper()
	c := (&fakeDevice{}).computer(t)
	var pieces []string
	var typed string
	taps, reads := 0, 0
	var sent time.Time
	var confirmed string
	c.call = func(ctx context.Context, tool string, args map[string]any, out any) error {
		switch tool {
		case "mobile_observe":
			reads++
			value := typed
			if len(pieces) > 0 {
				switch mode {
				case "delayed":
					elapsed := time.Since(sent)
					if elapsed < 2*time.Second {
						piece := pieces[len(pieces)-1]
						visible := min(len(piece)-1, int(elapsed/(20*time.Millisecond)))
						value = typed[:len(typed)-len(piece)+visible]
					}
				case "stalled":
					value = typed[:len(typed)-1]
				case "extra text":
					value += "x"
				case "blocked":
					<-ctx.Done()
					return ctx.Err()
				}
			}
			if value == typed {
				confirmed = typed
			}
			if mode == "flattened" || mode == "delayed" {
				value = strings.ReplaceAll(value, "\n", " ")
			}
			value = strings.ReplaceAll(value, "\n", "&#10;")
			attrs := `text="` + value + `" multi-line="true"`
			if value == "" {
				attrs = `text="Share your thoughts…" hint="Share your thoughts…" showing-hint-text="true" multi-line="true"`
			} else if mode == "stale hint" {
				attrs += ` hint="Share your thoughts…" showing-hint-text="true"`
			}
			source := strings.Replace(androidFixture("me"), `text="Old bio"`, attrs, 1)
			if mode == "single line" || (mode == "lost multiline" && len(pieces) == 1) {
				source = strings.ReplaceAll(source, `multi-line="true"`, "")
			}
			if len(pieces) == 2 {
				switch mode {
				case "lost focus":
					source = strings.ReplaceAll(source, `focused="true"`, `focused="false"`)
				case "changed field":
					source = strings.ReplaceAll(source, `resource-id="bio"`, `resource-id="other"`)
				case "wrong prefix":
					source = strings.Replace(source, "aaa", "aab", 1)
				case "lost guard":
					source = strings.ReplaceAll(source, `resource-id="header"`, `resource-id="other"`)
				case "read error":
					return errors.New("source unavailable")
				}
			}
			out.(*sdk.MCPResult).StructuredContent = map[string]any{"source": source}
		case "mobile_action":
			switch args["action"] {
			case "tap":
				taps++
				return nil
			case "key":
				if args["key"] != "enter" {
					t.Fatalf("unexpected key: %v", args)
				}
				pieces = append(pieces, "\n")
			case "text":
				piece := args["text"].(string)
				if len(piece) == 0 || len(piece) > 256 || !plainASCII(piece) || args["replace"] != nil {
					t.Fatalf("invalid text dispatch: %v", args)
				}
				pieces = append(pieces, piece)
			default:
				t.Fatalf("unexpected action: %v", args)
			}
			if confirmed != typed || taps != 1 || reads < len(pieces)+1 {
				t.Fatal("missing verification between writes or repeated tap")
			}
			sent = time.Now()
			typed += pieces[len(pieces)-1]
			if mode == "write error" && len(pieces) == 2 {
				return errors.New("response lost")
			}
		default:
			t.Fatalf("unexpected tool: %s", tool)
		}
		return nil
	}
	_, err := c.NativeGuarded("native_type", "com.example", []string{"header", "Share your thoughts…"}, "bio", text, map[string]string{"header": "me", "bio": ""}, 0)
	if err == nil && (confirmed != text || typed != text) {
		t.Fatalf("incomplete verification: reads=%d pieces=%d", reads, len(pieces))
	}
	if len(pieces) == 0 && taps != 0 {
		t.Fatal("invalid input reached the device")
	}
	return pieces, err
}

func TestAndroidLongTyping(t *testing.T) {
	line := strings.Repeat("a", 200)
	draft := line + "\n" + line + "\n" + line[:198]
	for _, mode := range []string{"exact", "flattened"} {
		pieces, err := runAndroidTyping(t, draft, mode)
		if err != nil || len(pieces) != 5 || pieces[1] != "\n" || pieces[3] != "\n" {
			t.Fatalf("%s: %v, pieces=%q", mode, err, pieces)
		}
	}
	for _, text := range []string{strings.Repeat("x", 3000), "\nfirst\n\n  second  \n", strings.Repeat(" ", 257) + "end", strings.Repeat("word ", 580)} {
		if _, err := runAndroidTyping(t, text, "exact"); err != nil {
			t.Fatal(err)
		}
	}
	if piece := nextAndroidPiece(strings.Repeat("word ", 60)); len(piece) != 255 || !strings.HasSuffix(piece, " ") {
		t.Fatal("split inside a word")
	}
}

func TestAndroidTypingStopsWithoutReplay(t *testing.T) {
	for _, mode := range []string{"single line", "lost multiline"} {
		pieces, err := runAndroidTyping(t, "one\ntwo", mode)
		if err == nil || strings.Contains(strings.Join(pieces, ""), "\n") {
			t.Fatalf("%s sent Enter or succeeded: %v", mode, err)
		}
	}
	for _, text := range []string{"one\ttwo", "one\rtwo", "café", "50%", "a\x7f", "a\x00"} {
		pieces, err := runAndroidTyping(t, text, "exact")
		if err == nil || !strings.Contains(err.Error(), "native_replace") || len(pieces) > 0 {
			t.Fatalf("input %q: %v", text, err)
		}
	}
}

func TestAndroidMultilineValueGuards(t *testing.T) {
	field := androidNode{kind: "android.widget.EditText", id: "draft", value: "one  two", multiline: true, visible: true, enabled: true}
	for _, expected := range []string{"one\n\ntwo", "one  two", "one\ntwo", "one\n two!"} {
		_, err := matchAndroid([]androidNode{field}, nil, "", false, false, map[string]string{"draft": expected})
		if (err == nil) != (expected == "one\n\ntwo" || expected == "one  two") {
			t.Fatalf("%q: %v", expected, err)
		}
	}
	field.kind = "android.widget.TextView"
	if field.matchesValue("one\n\ntwo") {
		t.Fatal("account guard was relaxed")
	}
}

func TestAndroidTypingWaitsForPrefix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := strings.Repeat("a", 228) + " "
		last := strings.Repeat("b", 176)
		start := time.Now()
		pieces, err := runAndroidTyping(t, first+"\n"+last, "delayed")
		if err != nil || len(pieces) != 3 || pieces[0] != first || pieces[1] != "\n" || pieces[2] != last {
			t.Fatalf("delayed 406-byte draft: %v, writes=%d", err, len(pieces))
		}
		// Seven 300ms waits for each of the three writes, including Enter.
		if elapsed := time.Since(start); elapsed != 6300*time.Millisecond {
			t.Fatalf("unexpected polling time %v", elapsed)
		}
	})
}

func TestAndroidTypingReadbackDeadline(t *testing.T) {
	for _, mode := range []string{"stalled", "blocked", "extra text", "wrong prefix", "lost focus", "changed field", "lost guard", "read error", "write error"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				pieces, err := runAndroidTyping(t, strings.Repeat("a", 600), mode)
				want, writes, elapsed := "native typing was interrupted after 256 of 600 bytes; inspect before retrying", 2, time.Duration(0)
				if mode == "stalled" || mode == "blocked" {
					want, writes, elapsed = "native typing was interrupted after 0 of 600 bytes; inspect before retrying", 1, 7560*time.Millisecond
				}
				if mode == "extra text" {
					want, writes = "native typing was interrupted after 0 of 600 bytes; inspect before retrying", 1
				}
				if err == nil || err.Error() != want || len(pieces) != writes || time.Since(start) != elapsed {
					t.Fatalf("err=%v writes=%d elapsed=%v", err, len(pieces), time.Since(start))
				}
			})
		})
	}
}

func TestAndroidTypingWithStaleHintFlag(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := strings.Repeat("a", 216) + "sample words "
		last := strings.Repeat("b", 177)
		start := time.Now()
		pieces, err := runAndroidTyping(t, first+last, "stale hint")
		if err != nil || len(pieces) != 2 || pieces[0] != first || pieces[1] != last || time.Since(start) != 0 {
			t.Fatalf("406-byte draft: err=%v writes=%d elapsed=%v", err, len(pieces), time.Since(start))
		}
	})
}
