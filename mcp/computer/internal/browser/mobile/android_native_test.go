package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func androidFixture(handle string) string {
	return `<hierarchy rotation="0"><node package="com.example" class="android.widget.FrameLayout" enabled="true" bounds="[0,0][100,200]">` +
		fmt.Sprintf(`<node package="com.example" resource-id="header" class="android.widget.TextView" text="%s" enabled="true" bounds="[0,0][100,20]"/>`, handle) +
		`<node package="com.example" class="android.widget.Button" content-desc="Edit profile" clickable="true" enabled="true" bounds="[0,20][100,50]"><node package="com.example" text="Edit profile" enabled="true" bounds="[10,25][90,45]"/></node>` +
		`<node package="com.example" resource-id="bio" class="android.widget.EditText" text="Old bio" focused="true" clickable="true" enabled="true" bounds="[0,60][100,100]"/>` +
		`<node package="com.example" text="test-account" enabled="true" bounds="[0,110][100,150]"/></node></hierarchy>`
}

func TestNativeWaitErrors(t *testing.T) {
	const waitTimeout = "native screen wait timed out; no input replayed"
	unreachable := errors.New("http 502: target unreachable")
	for _, tc := range []struct {
		name string
		want string
	}{
		{"timeout during read", waitTimeout},
		{"timeout between reads", waitTimeout},
		{"gateway failure", unreachable.Error()},
		{"caller canceled", context.Canceled.Error()},
		{"caller deadline", context.DeadlineExceeded.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				device := &fakeDevice{screens: []string{androidFixture("test-account")}}
				c := device.computer(t)
				parentTimeout := time.Hour
				if tc.name == "caller deadline" {
					parentTimeout = 5 * time.Millisecond
				}
				parent, cancel := context.WithTimeout(t.Context(), parentTimeout)
				defer cancel()
				defer c.BindRequest(parent)()
				read := c.call
				c.call = func(ctx context.Context, tool string, args map[string]any, out any) error {
					if tool != "mobile_observe" {
						t.Fatalf("unexpected call to %s", tool)
					}
					switch tc.name {
					case "timeout between reads":
						return read(ctx, tool, args, out)
					case "gateway failure":
						return unreachable
					case "caller canceled":
						cancel()
					}
					<-ctx.Done()
					return fmt.Errorf("http 502: target unreachable: %v", ctx.Err())
				}
				_, err := c.NativeGuarded("native_wait", "com.example", []string{"missing"}, "", "", nil, 50)
				if err == nil || err.Error() != tc.want {
					t.Fatalf("got %v, want %q", err, tc.want)
				}
			})
		})
	}
}

func TestAndroidGuardsRejectWrongStateBeforeInput(t *testing.T) {
	for _, mode := range []string{"good", "wrong_account", "wrong_app", "ambiguous", "disabled", "password", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			source := androidFixture("test-account")
			switch mode {
			case "wrong_account":
				source = androidFixture("main-account")
			case "wrong_app":
				source = strings.ReplaceAll(source, "com.example", "com.other")
			case "ambiguous":
				source = strings.Replace(source, `</hierarchy>`, `<node package="com.example" resource-id="header" text="test-account" enabled="true" bounds="[0,0][100,20]"/></hierarchy>`, 1)
			case "disabled":
				source = strings.ReplaceAll(source, `enabled="true"`, `enabled="false"`)
			case "password":
				source = strings.Replace(source, `resource-id="header"`, `password="true" resource-id="header"`, 1)
			case "malformed":
				source = source[:len(source)-15]
			}
			inputs := 0
			c, _ := New(api.SessionTarget{}, func(_ context.Context, tool string, args map[string]any, out any) error {
				if tool == "mobile_observe" {
					b, _ := json.Marshal(sdk.MCPResult{StructuredContent: map[string]any{"source": source}})
					return json.Unmarshal(b, out)
				}
				if tool == "mobile_action" {
					inputs++
				}
				return nil
			})
			c.lease = lease{ID: "s", Status: "active", ExpiresAt: time.Now().Add(time.Hour).Unix(), Device: device{Platform: "android", Driver: "adb", Capabilities: []string{"source", "replace_text"}}}
			c.display = api.DisplaySize{Width: 100, Height: 200}
			c.ttl = 900
			_, err := c.NativeGuarded("native_tap", "com.example", []string{"header", "Edit profile"}, "Edit profile", "", map[string]string{"header": "test-account"}, 0)
			if (err == nil) != (mode == "good") || (inputs > 0) != (mode == "good") {
				t.Fatalf("err=%v inputs=%d", err, inputs)
			}
		})
	}
}

func TestAndroidReadAndReplacementVerification(t *testing.T) {
	for _, mode := range []string{"read", "replace", "clear", "wrong_focus", "unverified", "unicode"} {
		t.Run(mode, func(t *testing.T) {
			source := androidFixture("test-account")
			inputs := 0
			c, _ := New(api.SessionTarget{}, func(_ context.Context, tool string, args map[string]any, out any) error {
				if tool == "mobile_observe" {
					b, _ := json.Marshal(sdk.MCPResult{StructuredContent: map[string]any{"source": source}})
					return json.Unmarshal(b, out)
				}
				if tool == "mobile_action" {
					inputs++
					if args["action"] == "tap" && mode == "wrong_focus" {
						source = strings.ReplaceAll(source, `focused="true"`, `focused="false"`)
					}
					if args["action"] == "text" {
						if args["replace"] != true || args["expected_resource_id"] != "bio" || args["expected_current"] != "Old bio" {
							t.Fatal(args)
						}
						if mode != "unverified" {
							replacement := "New bio"
							if mode == "clear" {
								replacement = ""
							}
							source = strings.ReplaceAll(source, "Old bio", replacement)
						}
					}
				}
				return nil
			})
			c.lease = lease{ID: "s", Status: "active", ExpiresAt: time.Now().Add(time.Hour).Unix(), Device: device{Platform: "android", Driver: "adb", Capabilities: []string{"source", "replace_text"}}}
			c.display = api.DisplaySize{Width: 100, Height: 200}
			c.ttl = 900
			action, text := "native_replace", "New bio"
			if mode == "read" {
				action, text = "native_read", ""
			}
			if mode == "clear" {
				action, text = "native_clear", ""
			}
			if mode == "unicode" {
				text = "bio 💬"
			}
			value, err := c.NativeGuarded(action, "com.example", []string{"header", "bio"}, "bio", text, map[string]string{"header": "test-account"}, 0)
			if (err == nil) != (mode == "read" || mode == "replace" || mode == "clear") {
				t.Fatal(err)
			}
			if mode == "read" && (value != "Old bio" || inputs != 0) {
				t.Fatal(value, inputs)
			}
			if mode == "wrong_focus" && inputs != 1 {
				t.Fatal("sent text after focus changed")
			}
			if mode == "unicode" && inputs != 0 {
				t.Fatal("unsupported bytes changed the field")
			}
		})
	}
}

func TestAndroidEditableFieldClasses(t *testing.T) {
	const auto = "android.widget.AutoCompleteTextView"
	for _, tc := range []struct {
		name, action, kind, afterKind, input string
		wantActions                          string
		wantError                            bool
	}{
		{"regular text", "native_type", "android.widget.EditText", "android.widget.EditText", "hello", "tap,text", false},
		{"autocomplete", "native_replace", auto, auto, "café 🎉", "tap,text", false},
		{"multi autocomplete", "native_type", "android.widget.MultiAutoCompleteTextView", "android.widget.MultiAutoCompleteTextView", "hello", "tap,text", false},
		{"search autocomplete", "native_replace", "androidx.appcompat.widget.SearchView$SearchAutoComplete", "androidx.appcompat.widget.SearchView$SearchAutoComplete", "café", "tap,text", false},
		{"plain text view", "native_type", "android.widget.TextView", "android.widget.TextView", "hello", "", true},
		{"class changed after input", "native_replace", auto, "android.widget.EditText", "café", "tap,text", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := func(kind, value string) string {
				screen := strings.ReplaceAll(androidFixture("test-account"), "android.widget.EditText", kind)
				return strings.Replace(screen, "Old bio", value, 1)
			}
			before := field(tc.kind, "")
			device := &fakeDevice{screens: []string{before, before, field(tc.afterKind, tc.input)}}
			c := device.computer(t, "source", "replace_text", "replace_text_resizable")
			call := c.call
			var actions []string
			c.call = func(ctx context.Context, tool string, args map[string]any, out any) error {
				if tool == "mobile_action" {
					action := args["action"].(string)
					actions = append(actions, action)
					if action == "text" {
						if args["text"] != tc.input {
							t.Fatalf("sent text %q, want %q", args["text"], tc.input)
						}
						if tc.action == "native_replace" && (args["replace"] != true || args["expected_class"] != tc.kind || args["expected_resource_id"] != "bio") {
							t.Fatalf("unexpected replacement arguments: %v", args)
						}
					}
				}
				return call(ctx, tool, args, out)
			}
			_, err := c.NativeGuarded(tc.action, "com.example", []string{"header"}, "bio", tc.input, nil, 0)
			if (err != nil) != tc.wantError || strings.Join(actions, ",") != tc.wantActions {
				t.Fatalf("err = %v, actions = %v", err, actions)
			}
		})
	}
}

func TestAndroidEnabledAccountInsideDisabledLayout(t *testing.T) {
	for _, mode := range []string{"enabled_row", "disabled_row", "hidden_layout"} {
		t.Run(mode, func(t *testing.T) {
			visible, enabled := "true", "true"
			if mode == "disabled_row" {
				enabled = "false"
			}
			if mode == "hidden_layout" {
				visible = "false"
			}
			source := fmt.Sprintf(`<hierarchy><node package="com.example" enabled="false" visible-to-user="%s" bounds="[0,0][100,200]"><node package="com.example" enabled="%s" clickable="true" content-desc="test-account, 3 notifications" bounds="[0,20][100,80]"><node package="com.example" enabled="true" text="test-account" bounds="[10,30][90,60]"/></node></node></hierarchy>`, visible, enabled)
			nodes, err := androidTree(source, "com.example", 100, 200)
			if err != nil {
				t.Fatal(err)
			}
			_, err = matchAndroid(nodes, []string{"test-account"}, "test-account", true, true, nil)
			if (err == nil) != (mode == "enabled_row") {
				t.Fatalf("unexpected match: %v", err)
			}
		})
	}
}

func TestAndroidDirectChildPathScopesRepeatedFields(t *testing.T) {
	source := `<hierarchy><node package="com.example" enabled="true" bounds="[0,0][100,200]"><node package="com.example" resource-id="bio" enabled="true" bounds="[0,0][100,100]"><node package="com.example" resource-id="form" class="android.widget.EditText" enabled="true" bounds="[0,0][100,100]"><node package="com.example" class="android.widget.EditText" text="bio value" enabled="true" clickable="true" bounds="[0,30][100,100]"/></node></node><node package="com.example" class="android.widget.EditText" text="other field" enabled="true" bounds="[0,110][100,190]"/></node></hierarchy>`
	nodes, err := androidTree(source, "com.example", 100, 200)
	if err != nil {
		t.Fatal(err)
	}
	n, err := matchAndroid(nodes, nil, "bio > form > android.widget.EditText", false, true, nil)
	if err != nil || n.value != "bio value" {
		t.Fatal(n, err)
	}
	for _, path := range []string{"wrong > form > android.widget.EditText", "bio > form > android.widget.Button"} {
		if _, err := matchAndroid(nodes, nil, path, false, false, nil); err == nil {
			t.Fatal("accepted wrong path", path)
		}
	}
}

func TestAndroidDuplicateComposeButtonMustBeNestedAndIdentical(t *testing.T) {
	for _, mode := range []string{"same_button", "different_bounds", "separate_buttons"} {
		source := `<hierarchy><node package="com.example" enabled="true" bounds="[0,0][100,200]"><node package="com.example" content-desc="Back" clickable="true" enabled="true" bounds="[0,0][100,50]"><node package="com.example" content-desc="Back" clickable="true" enabled="true" bounds="[0,0][100,50]"/></node></node></hierarchy>`
		if mode == "different_bounds" {
			source = strings.Replace(source, `bounds="[0,0][100,50]"/>`, `bounds="[10,0][100,50]"/>`, 1)
		}
		if mode == "separate_buttons" {
			source = strings.Replace(source, `/></node></node>`, `/></node><node package="com.example" content-desc="Back" clickable="true" enabled="true" bounds="[0,0][100,50]"/></node>`, 1)
		}
		nodes, err := androidTree(source, "com.example", 100, 200)
		if err != nil {
			t.Fatal(err)
		}
		_, err = matchAndroid(nodes, nil, "Back", false, true, nil)
		if (err == nil) != (mode == "same_button") {
			t.Fatal(mode, err)
		}
	}
}

func TestAndroidReplacementAdvancesOnlyEditedFieldGuard(t *testing.T) {
	source := androidFixture("test-account")
	c, _ := New(api.SessionTarget{}, func(_ context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_observe" {
			b, _ := json.Marshal(sdk.MCPResult{StructuredContent: map[string]any{"source": source}})
			return json.Unmarshal(b, out)
		}
		if tool == "mobile_action" && args["action"] == "text" {
			source = strings.Replace(source, "Old bio", "New bio", 1)
		}
		return nil
	})
	c.lease = lease{ID: "s", Status: "active", ExpiresAt: time.Now().Add(time.Hour).Unix(), Device: device{Platform: "android", Driver: "adb", Capabilities: []string{"source", "replace_text"}}}
	c.display = api.DisplaySize{Width: 100, Height: 200}
	c.ttl = 900
	guards := map[string]string{"header": "test-account", "bio": "Old bio"}
	if _, err := c.NativeGuarded("native_replace", "com.example", []string{"header"}, "bio", "New bio", guards, 0); err != nil {
		t.Fatal(err)
	}
	if guards["bio"] != "Old bio" {
		t.Fatal("caller guards mutated")
	}
}

func TestAndroidSecureSelectorRequiresOnePasswordField(t *testing.T) {
	source := strings.Replace(androidFixture("test-account"), `text="Old bio"`, `password="true" text=""`, 1)
	nodes, err := androidTree(source, "com.example", 100, 200)
	if err != nil {
		t.Fatal(err)
	}
	field, err := matchAndroid(nodes, []string{"header"}, "android.widget.EditText[password=true]", false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes = append(nodes, field)
	if _, err = matchAndroid(nodes, []string{"header"}, "android.widget.EditText[password=true]", false, false, nil); err == nil {
		t.Fatal("ambiguous password target accepted")
	}
}

func TestAndroidHintValues(t *testing.T) {
	for _, tc := range []struct {
		name, kind, attributes, want string
	}{
		{"displayed hint", "EditText", `text="Search" hint="Search" showing-hint-text="true"`, ""},
		{"hint without text", "EditText", `text="" hint="Search" showing-hint-text="true"`, ""},
		{"hint only dump", "EditText", `text="Search" hint="Search"`, ""},
		{"real input", "EditText", `text="abc" hint="Search"`, "abc"},
		{"literal hint", "EditText", `text="Search" hint="Search" showing-hint-text="false"`, "Search"},
		{"no hint metadata", "EditText", `text="Search"`, "Search"},
		{"label", "TextView", `text="Search" hint="Search"`, "Search"},
		{"autocomplete", "AutoCompleteTextView", `text="Search" hint="Search" showing-hint-text="true"`, ""},
		{"stale flag", "EditText", `text="A real draft…" hint="Share your thoughts…" showing-hint-text="true"`, "A real draft…"},
		{"flag without hint", "EditText", `text="abc" showing-hint-text="true"`, "abc"},
		{"empty hint", "EditText", `text="abc" hint="" showing-hint-text="true"`, "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := strings.Replace(androidFixture("me"), `class="android.widget.EditText" text="Old bio"`, `class="android.widget.`+tc.kind+`" `+tc.attributes, 1)
			nodes, err := androidTree(source, "com.example", 100, 200)
			if err != nil {
				t.Fatal(err)
			}
			field, err := matchAndroid(nodes, []string{"header"}, "bio", false, false, nil)
			if err != nil || field.value != tc.want {
				t.Fatalf("value=%q want=%q err=%v", field.value, tc.want, err)
			}
			if field.matches("Search", false) != (tc.want == "" || tc.want == "Search") {
				t.Fatal("wrong visible hint match")
			}
			if tc.want != "" && field.hint != "" {
				t.Fatal("nonempty field matched a hidden placeholder")
			}
			if tc.want != "" {
				device := &fakeDevice{screens: []string{source}}
				_, err = device.computer(t).NativeGuarded("native_type", "com.example", []string{"header"}, "bio", "draft", nil, 0)
				if err == nil || len(device.taps) != 0 {
					t.Fatal("accepted a nonempty or noneditable field")
				}
			}
		})
	}
}

func TestAndroidTypeAndClearWithHint(t *testing.T) {
	const hint = "Share your thoughts…"
	const draft = "Test draft - not posted"
	screen := func(value string, showing bool) string {
		attrs := fmt.Sprintf(`text="%s" hint="%s" showing-hint-text="%t"`, value, hint, showing)
		return strings.Replace(androidFixture("me"), `text="Old bio"`, attrs, 1)
	}
	empty, filled := screen(hint, true), screen(draft, false)
	changed := &fakeDevice{screens: []string{empty, filled}}
	_, err := changed.computer(t).NativeGuarded("native_type", "com.example", []string{"header"}, "bio", draft, nil, 0)
	if err == nil || !strings.Contains(err.Error(), "changed after focus") || changed.reads != 2 {
		t.Fatalf("field became nonempty on focus: reads=%d err=%v", changed.reads, err)
	}
	device := &fakeDevice{screens: []string{empty, empty, filled, filled, filled, empty}}
	c := device.computer(t, "source", "replace_text")
	call := c.call
	var texts []string
	c.call = func(ctx context.Context, tool string, args map[string]any, out any) error {
		if tool == "mobile_action" && args["action"] == "text" {
			texts = append(texts, args["text"].(string))
			if args["text"] == "" && (args["replace"] != true || args["expected_current"] != draft) {
				t.Fatalf("incorrect clear guard: %v", args)
			}
		}
		return call(ctx, tool, args, out)
	}
	markers := []string{"header", hint}
	guard := map[string]string{"bio": ""}
	if _, err := c.NativeGuarded("native_type", "com.example", markers, "bio", draft, guard, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NativeGuarded("native_clear", "com.example", []string{"header"}, "bio", "", nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NativeGuarded("native_wait", "com.example", markers, "", "", guard, 100); err != nil {
		t.Fatal(err)
	}
	if len(texts) != 2 || texts[0] != draft || texts[1] != "" {
		t.Fatalf("text actions=%q", texts)
	}
}
