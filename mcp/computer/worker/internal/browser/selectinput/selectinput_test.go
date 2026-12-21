package selectinput

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/chromedp/chromedp"
)

func TestNativeSelectReconciliation(t *testing.T) {
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" {
		t.Skip("set RUN_COMPUTER_APP_BROWSER_TESTS=1")
	}
	parent := t.Context()
	if bin := os.Getenv("CHROME_BIN"); bin != "" {
		opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(bin))
		alloc, cancel := chromedp.NewExecAllocator(parent, opts...)
		defer cancel()
		parent = alloc
	}
	browser, closeBrowser := chromedp.NewContext(parent)
	defer closeBrowser()
	ctx, cancel := context.WithTimeout(browser, 30*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Navigate("about:blank")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, mutation string
		ok             bool
	}{
		{"reordered", "copy.prepend(copy.lastElementChild)", true},
		{"delayed mount", "copy.remove(); setTimeout(() => document.body.append(copy), 270)", true},
		{"ambiguous", "document.body.append(copy.cloneNode(true))", false},
		{"different control", "copy.name='other'", false},
		{"hidden", "copy.hidden=true", false},
		{"wrong value", "copy.options[1].value='unexpected'", false},
		{"lost existing selection", "copy.options[0].selected=false", false},
		{"missing", "copy.remove()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			js := `document.body.innerHTML='<select multiple id="bet" name="sizes"><option value="a" selected>Small</option><option value="b">Large</option></select>';
   window.changes=0;
   document.querySelector('#bet').onchange=function(){
    window.changes++;
    const copy=this.cloneNode(true);
    copy.options[1].selected=true;
    this.replaceWith(copy);
    ` + tc.mutation + `
   };true`
			if err := chromedp.Run(ctx, chromedp.Evaluate(js, nil)); err != nil {
				t.Fatal(err)
			}
			req := Request{Value: "b", Mode: "add"}
			if _, err := Select(ctx, Target{Selector: "[", HasPoint: true, X: 10, Y: 10}, req); !api.InputNotDispatched(err) {
				t.Fatalf("invalid selector: %v", err)
			}
			res, err := Select(ctx, Target{Selector: "#bet"}, req)
			if (err == nil) != tc.ok || api.InputNotDispatched(err) {
				t.Fatalf("selection: %+v, %v", res, err)
			}
			want := "Small, Large"
			if tc.name == "reordered" {
				want = "Large, Small"
			}
			if tc.ok && (len(res.Selected) != 2 || res.CurrentValue != want) {
				t.Fatalf("stale selected labels: %+v", res)
			}
			var n int
			if err := chromedp.Run(ctx, chromedp.Evaluate("window.changes", &n)); err != nil || n != 1 {
				t.Fatalf("change events=%d err=%v", n, err)
			}
		})
	}
}
