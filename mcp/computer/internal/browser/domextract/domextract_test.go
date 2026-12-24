package domextract

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/chromedp/chromedp"
)

func TestRunPreservesBlockSpacingInText(t *testing.T) {
	if testing.Short() {
		t.Skip("real Chromium extraction is covered by tier 2")
	}
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()

	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	html := `<html><head><title>Example Domain</title></head><body><main><h1>Example Domain</h1><p>This domain is for use in documentation examples without needing permission.</p><p>Avoid use in operations.</p><a href="https://example.com/more">Learn more</a></main></body></html>`
	page := "data:text/html," + url.PathEscape(html)
	if err := chromedp.Run(ctx, chromedp.Navigate(page), chromedp.WaitReady("body")); err != nil {
		if strings.Contains(err.Error(), "exec") || strings.Contains(err.Error(), "Chrome") {
			t.Skipf("chrome unavailable: %v", err)
		}
		t.Fatalf("navigate: %v", err)
	}

	out, err := Run(ctx, computer.ExtractOptions{
		Formats: []string{"text", "markdown", "links", "structured_data"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	wantText := "Example Domain\n\nThis domain is for use in documentation examples without needing permission.\n\nAvoid use in operations.\n\nLearn more"
	if out.Text != wantText {
		t.Fatalf("text spacing mismatch:\n got: %q\nwant: %q", out.Text, wantText)
	}
	if !strings.Contains(out.Markdown, "# Example Domain\n\nThis domain is for use") {
		t.Fatalf("markdown did not preserve heading paragraph break: %q", out.Markdown)
	}
}

func TestRunExtractsRegions(t *testing.T) {
	if testing.Short() {
		t.Skip("real Chromium extraction is covered by tier 2")
	}
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()

	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	html := `<html><head><title>Regions</title></head><body>
		<section id="contact" style="margin-top:40px;width:420px;height:140px">
			<h2>Affiliate contact</h2>
			<p>Email partners@example.com for platform partnerships.</p>
		</section>
	</body></html>`
	page := "data:text/html," + url.PathEscape(html)
	if err := chromedp.Run(ctx, chromedp.Navigate(page), chromedp.WaitReady("#contact")); err != nil {
		if strings.Contains(err.Error(), "exec") || strings.Contains(err.Error(), "Chrome") {
			t.Skipf("chrome unavailable: %v", err)
		}
		t.Fatalf("navigate: %v", err)
	}

	out, err := Run(ctx, computer.ExtractOptions{
		Formats: []string{"regions"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Regions) == 0 {
		t.Fatalf("regions empty")
	}
	got := out.Regions[0]
	if got.Selector != "#contact" || got.Heading != "Affiliate contact" {
		t.Fatalf("region identity mismatch: %#v", got)
	}
	if got.Rect.Width <= 0 || got.Rect.Height <= 0 || got.CoordinateFrame != "document_css_px" {
		t.Fatalf("region geometry mismatch: %#v", got)
	}
	if out.Text != "" || out.Markdown != "" {
		t.Fatalf("formats=regions should filter text fields: text=%q markdown=%q", out.Text, out.Markdown)
	}
}

func TestRunFullBodyPreservesContactFooterAndProtocolLinks(t *testing.T) {
	if testing.Short() {
		t.Skip("real Chromium extraction is covered by tier 2")
	}
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	html := `<html><body><header><p>Business header</p></header><main><p>Restaurant menu</p></main><footer><p>Email footer@restaurant.example</p><a href="mailto:footer@restaurant.example">Email us</a><a href="tel:+33123456789">Call</a></footer><script>fake@vendor.example</script><div hidden>hidden@vendor.example</div></body></html>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html,"+url.PathEscape(html)), chromedp.WaitReady("body")); err != nil {
		if strings.Contains(err.Error(), "exec") || strings.Contains(err.Error(), "Chrome") {
			t.Skipf("chrome unavailable: %v", err)
		}
		t.Fatal(err)
	}
	for _, readability := range []bool{true, false} {
		out, err := Run(ctx, computer.ExtractOptions{Formats: []string{"text", "markdown", "html", "links"}, Readability: readability})
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{out.Text, out.Markdown, out.HTML} {
			if strings.Contains(value, "footer@restaurant.example") == readability {
				t.Fatalf("readability=%v failed footer policy: %s", readability, value)
			}
			if strings.Contains(value, "fake@") || strings.Contains(value, "hidden@") {
				t.Fatal("excluded content leaked into extraction")
			}
		}
		mail, phone := false, false
		for _, link := range out.Links {
			mail = mail || link.URL == "mailto:footer@restaurant.example"
			phone = phone || link.URL == "tel:+33123456789"
		}
		if !mail || !phone {
			t.Fatalf("contact links missing: %+v", out.Links)
		}
	}
}

func TestRunSerializesLiveFormStateOutsideViewport(t *testing.T) {
	if testing.Short() {
		t.Skip("real Chromium fixture")
	}
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	fixture := `<body><form style="margin-top:4000px"><select id="country"><option value="GB" selected>UK</option><option value="ES">Spain</option></select><select id="multi" multiple><option selected>A</option><option>B</option></select><input id="town" value="London"><input id="check" type="checkbox" checked><textarea id="notes">old</textarea><input id="secret" type="password" value="secret"></form></body>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html,"+url.PathEscape(fixture)), chromedp.WaitReady("#country"), chromedp.Evaluate(`document.querySelector('#country').value='ES';document.querySelector('#multi').options[0].selected=false;document.querySelector('#multi').options[1].selected=true;document.querySelector('#town').value='Madrid';document.querySelector('#check').checked=false;document.querySelector('#notes').value='new';`, nil)); err != nil {
		t.Fatal(err)
	}
	out, err := Run(ctx, computer.ExtractOptions{Formats: []string{"html"}, Readability: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`value="ES" selected`, `value="Madrid"`, `>new</textarea>`, `<option selected="">B</option>`} {
		if !strings.Contains(out.HTML, want) {
			t.Fatalf("missing %q in %s", want, out.HTML)
		}
	}
	if strings.Contains(out.HTML, `value="GB" selected`) || strings.Contains(out.HTML, `checked`) || strings.Contains(out.HTML, `secret" value="secret`) {
		t.Fatalf("stale or secret state: %s", out.HTML)
	}
	var original string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#country').outerHTML`, &original)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(original, `value="GB" selected`) {
		t.Fatal("snapshot mutated original attributes")
	}
}

func TestRunKeepsTextOutsideParagraphs(t *testing.T) {
	if testing.Short() {
		t.Skip("real Chromium extraction is covered by tier 2")
	}
	ctx, cancel := chromedp.NewContext(context.Background())
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	html := `<body><h1>Plan</h1><div>Price: 49 EUR</div><div><span>Status:</span> <span>Active</span></div>
<div>See <a href="/d">the docs</a> or<br>ask <b>us</b><p>Inner para</p>tail</div>
<div style="display:flex"><span>Seats</span><span>12</span></div>
<nav><a href="/a">Alpha</a><a href="/b">Beta</a></nav>
<table><caption>Usage</caption><tr><td>Used</td><td><div>3</div><div>GB</div></td></tr><tr><td>Free</td><td><table><tr><td>nested</td></tr></table></td></tr></table>
<pre>line 1
  line 2</pre>
<div style="display:none">Closed menu</div><div hidden>Hidden</div><p>Footer para</p></body>`
	if err := chromedp.Run(ctx, chromedp.Navigate("data:text/html,"+url.PathEscape(html)), chromedp.WaitReady("body")); err != nil {
		if strings.Contains(err.Error(), "exec") || strings.Contains(err.Error(), "Chrome") {
			t.Skipf("chrome unavailable: %v", err)
		}
		t.Fatal(err)
	}
	out, err := Run(ctx, computer.ExtractOptions{Formats: []string{"text", "markdown"}})
	if err != nil {
		t.Fatal(err)
	}
	blocks := []string{"Plan", "Price: 49 EUR", "Status: Active", "See the docs or ask us", "Inner para", "tail", "Seats", "12",
		"Alpha", "Beta", "Usage", "Used | 3 GB\nFree | nested", "line 1\n  line 2", "Footer para"}
	if want := strings.Join(blocks, "\n\n"); out.Text != want {
		t.Errorf("text:\n got %q\nwant %q", out.Text, want)
	}
	blocks[0], blocks[12] = "# Plan", "~~~\nline 1\n  line 2\n~~~"
	if want := strings.Join(blocks, "\n\n"); out.Markdown != want {
		t.Errorf("markdown:\n got %q\nwant %q", out.Markdown, want)
	}
	out, err = Run(ctx, computer.ExtractOptions{Formats: []string{"text"}, MaxChars: 20})
	if err != nil || len(out.Text) > 20 {
		t.Errorf("max_chars ignored: %q %v", out.Text, err)
	}
}
