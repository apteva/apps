package mobile

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const feedAttrs = `enabled="true" checkable="false" checked="false" selected="false"`

// feedPost renders one feed entry: a plain (not clickable) container holding
// the author, the body and an action bar whose Comment control is a
// description inside a clickable wrapper, as LinkedIn's feed exposes it.
func feedPost(y int, author, body string) string {
	p := fmt.Sprintf(`<node package="com.example" class="android.view.View" clickable="false" %s scrollable="false" bounds="[0,%d][100,%d]">`, feedAttrs, y, y+60)
	p += fmt.Sprintf(`<node package="com.example" class="android.widget.TextView" text="%s" %s scrollable="false" bounds="[5,%d][60,%d]"/>`, author, feedAttrs, y+2, y+12)
	p += fmt.Sprintf(`<node package="com.example" class="android.widget.Button" content-desc="%s" text="%s" clickable="true" %s scrollable="false" bounds="[0,%d][100,%d]"/>`, body, body, feedAttrs, y+14, y+40)
	p += fmt.Sprintf(`<node package="com.example" class="android.view.View" clickable="true" %s scrollable="false" bounds="[30,%d][50,%d]">`, feedAttrs, y+44, y+58)
	p += fmt.Sprintf(`<node package="com.example" class="android.view.View" content-desc="Comment" clickable="false" %s scrollable="false" bounds="[30,%d][50,%d]"/>`, feedAttrs, y+44, y+58)
	return p + `</node></node>`
}

// feedScreen is a header plus a scrollable feed ending at listBottom, with a
// tab bar drawn below it.
func feedScreen(listBottom int, posts ...string) string {
	return `<hierarchy rotation="0"><node package="com.example" class="android.widget.FrameLayout" ` + feedAttrs + ` scrollable="false" bounds="[0,0][100,200]">` +
		`<node package="com.example" resource-id="home" class="android.widget.TextView" text="Home" ` + feedAttrs + ` scrollable="false" bounds="[0,0][100,20]"/>` +
		fmt.Sprintf(`<node package="com.example" resource-id="feed" class="android.view.View" %s scrollable="true" bounds="[0,20][100,%d]">`, feedAttrs, listBottom) +
		strings.Join(posts, "") + `</node>` +
		`<node package="com.example" resource-id="tabs" class="android.view.View" content-desc="Comment" clickable="true" ` + feedAttrs + ` scrollable="false" bounds="[0,190][100,200]"/>` +
		`</node></hierarchy>`
}

func TestNativeListTarget(t *testing.T) {
	twoPosts := feedScreen(190, feedPost(20, "Ana", "Ana writes"), feedPost(85, "Ben", "Ben writes"))
	call := func(dev *fakeDevice, action, target string, opts NativeOptions) (string, error) {
		if opts.Container == "" {
			opts.Container = "feed"
		}
		return dev.computer(t).NativeGuardedWithOptions(action, "com.example", []string{"Home"}, target, "", nil, 0, opts)
	}
	t.Run("taps the control inside the named entry", func(t *testing.T) {
		dev := &fakeDevice{screens: []string{twoPosts}}
		if _, err := call(dev, "native_tap", "Ben >> Comment", NativeOptions{}); err != nil || len(dev.taps) != 1 {
			t.Fatalf("err=%v taps=%d", err, len(dev.taps))
		}
		// Ben's Comment wrapper is [30,129][50,143] on a 100x200 screen.
		if x, y := dev.taps[0]["x"].(float64), dev.taps[0]["y"].(float64); x != 0.4 || y != 0.68 {
			t.Fatalf("tapped %v,%v; want Ben's Comment at 0.4,0.68", x, y)
		}
	})
	t.Run("reads a part of the named entry", func(t *testing.T) {
		dev := &fakeDevice{screens: []string{twoPosts}}
		if v, err := call(dev, "native_read", "Ana >> android.widget.Button", NativeOptions{}); err != nil || v != "Ana writes" || len(dev.taps) != 0 {
			t.Fatalf("v=%q err=%v taps=%d", v, err, len(dev.taps))
		}
	})
	failures := map[string]struct {
		screen, action, target string
		opts                   NativeOptions
		want                   string
		absent                 bool
	}{
		"item in two entries":   {feedScreen(190, feedPost(20, "Ana", "First"), feedPost(85, "Ana", "Second")), "native_tap", "Ana >> Comment", NativeOptions{}, "one entry", false},
		"item not visible":      {twoPosts, "native_tap", "Cleo >> Comment", NativeOptions{}, "not visible", true},
		"part not in the entry": {twoPosts, "native_tap", "Ana >> Repost", NativeOptions{}, "one visible enabled", true},
		"part not clickable":    {twoPosts, "native_tap", "Ana >> Ana", NativeOptions{}, "one visible enabled", false},
		"not ITEM >> PART":      {twoPosts, "native_tap", "Comment", NativeOptions{}, "ITEM >> PART", false},
		"below the list edge":   {feedScreen(130, feedPost(20, "Ana", "Ana writes"), feedPost(85, "Ben", "Ben writes")), "native_tap", "Ben >> Comment", NativeOptions{}, "outside", true},
		"container not a list":  {twoPosts, "native_tap", "Ana >> Comment", NativeOptions{Container: "home"}, "not scrollable", false},
		"typing in a list":      {twoPosts, "native_type", "Ana >> Comment", NativeOptions{}, "only native_tap and native_read", false},
		"swipes on a tap":       {twoPosts, "native_tap", "Ana >> Comment", NativeOptions{MaxSwipes: 2}, "only valid for native_scroll_to", false},
	}
	for name, c := range failures {
		t.Run(name, func(t *testing.T) {
			dev := &fakeDevice{screens: []string{c.screen}}
			_, err := call(dev, c.action, c.target, c.opts)
			if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrNativeTargetAbsent) != c.absent || len(dev.taps) != 0 {
				t.Fatalf("err=%v taps=%d", err, len(dev.taps))
			}
		})
	}
	t.Run("scroll_to with items waits for the entry's control", func(t *testing.T) {
		// First screen: Ben's post starts but its Comment is below the list.
		// After one swipe the whole post is inside the list.
		cut := feedScreen(130, feedPost(20, "Ana", "Ana writes"), feedPost(85, "Ben", "Ben writes"))
		whole := feedScreen(130, feedPost(-20, "Ana", "Ana writes"), feedPost(45, "Ben", "Ben writes"), feedPost(110, "Cleo", "Cleo writes"))
		dev := &fakeDevice{screens: []string{cut, whole}}
		v, err := call(dev, "native_scroll_to", "Ben >> Comment", NativeOptions{Rows: "items"})
		if err != nil || v != "visible" || len(dev.swipes) != 1 || len(dev.taps) != 0 {
			t.Fatalf("v=%q err=%v swipes=%d taps=%d", v, err, len(dev.swipes), len(dev.taps))
		}
		// Without items the target keeps its clickable-row meaning: Ben's
		// name is in no clickable row, so the scroll stops with an error.
		dev = &fakeDevice{screens: []string{cut, whole}}
		if _, err := call(dev, "native_scroll_to", "Ben >> Comment", NativeOptions{}); err == nil || !strings.Contains(err.Error(), "clickable row") || len(dev.swipes) != 0 {
			t.Fatalf("clickable-row scroll: err=%v swipes=%d", err, len(dev.swipes))
		}
		// With a single visible entry the list's items grouping reads it as a
		// wrapper and splits it into parts, so ITEM and PART fall in different
		// entries: the target is absent and nothing is tapped.
		lone := feedScreen(130, feedPost(-20, "Ana", "Ana writes"), feedPost(45, "Ben", "Ben writes"))
		dev = &fakeDevice{screens: []string{lone}}
		if _, err := call(dev, "native_tap", "Ben >> Comment", NativeOptions{}); !errors.Is(err, ErrNativeTargetAbsent) || len(dev.taps) != 0 {
			t.Fatalf("lone entry: err=%v taps=%d", err, len(dev.taps))
		}
		// An item in two entries is ambiguous, not absent: no swiping.
		dev = &fakeDevice{screens: []string{feedScreen(190, feedPost(20, "Ana", "One"), feedPost(85, "Ana", "Two"))}}
		if _, err := call(dev, "native_scroll_to", "Ana >> Comment", NativeOptions{Rows: "items"}); err == nil || !strings.Contains(err.Error(), "one entry") || len(dev.swipes) != 0 {
			t.Fatalf("ambiguous scroll: err=%v swipes=%d", err, len(dev.swipes))
		}
		for _, bad := range []struct {
			action string
			opts   NativeOptions
		}{{"native_scroll_to", NativeOptions{Rows: "clickable"}}, {"native_tap", NativeOptions{Rows: "items"}}} {
			dev = &fakeDevice{screens: []string{whole}}
			if _, err := call(dev, bad.action, "Ben >> Comment", bad.opts); err == nil || len(dev.taps)+len(dev.swipes) != 0 {
				t.Fatalf("%s %+v accepted: %v", bad.action, bad.opts, err)
			}
		}
	})
	t.Run("needs selection state", func(t *testing.T) {
		dev := &fakeDevice{screens: []string{twoPosts}}
		_, err := dev.computer(t, "source", "source_only").NativeGuardedWithOptions("native_tap", "com.example", []string{"Home"}, "Ana >> Comment", "", nil, 0, NativeOptions{Container: "feed"})
		if err == nil || !strings.Contains(err.Error(), "selection_state") || len(dev.taps) != 0 {
			t.Fatalf("err=%v", err)
		}
		has := func(c *Computer) bool {
			for _, a := range c.Capabilities().Actions {
				if a == "native_list_target" {
					return true
				}
			}
			return false
		}
		if !has(dev.computer(t)) || has(dev.computer(t, "source", "source_only")) {
			t.Fatal("native_list_target must follow selection_state")
		}
	})
}
