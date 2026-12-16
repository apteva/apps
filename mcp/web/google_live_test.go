package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func liveAnchor(href, text string) map[string]any {
	return map[string]any{"tag": "a", "text": text, "visible": true, "attributes": map[string]any{"href": href}}
}

func shortenGoogleLiveTimers(t *testing.T) {
	t.Helper()
	budget, link, poll := googleLiveResolveBudget, googleLiveLinkTimeout, googleLivePollInterval
	googleLiveResolveBudget, googleLiveLinkTimeout, googleLivePollInterval = 400*time.Millisecond, 60*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() {
		googleLiveResolveBudget, googleLiveLinkTimeout, googleLivePollInterval = budget, link, poll
	})
}

// The HTML copy of a current Google page ends before the first result, so
// the results must come from the live page.
func TestSearchReadsGoogleResultsFromLivePageWhenHTMLCopyIsCut(t *testing.T) {
	shortenGoogleLiveTimers(t)
	plat := newFakePlatform()
	cut := `<div id="aio">` + strings.Repeat("x", 200000)
	plat.searchExtractResponses = []map[string]any{
		{"text": "Best plumbers in Austin are listed here", "current_url": "https://www.google.com/search?q=plumbers"},
		{"html": cut, "truncated": true}, {"html": cut, "truncated": true}, {"html": cut, "truncated": true},
	}
	plat.liveAnchors = []map[string]any{
		liveAnchor("/goto?url=CAESone&gsessionid=s", "The best plumbers in Austin\n\nYelp\nhttps://www.yelp.com › Home Services › Plumbing"),
		liveAnchor("/goto?url=CAEStwo&gsessionid=s", "Abacus Plumbing\n\nabacusplumbing.com\nhttps://www.abacusplumbing.com"),
		liveAnchor("https://direct.example/page", "Direct result\n\nDirect\nhttps://direct.example › page"),
	}
	plat.gotoTargets = map[string]string{
		"https://www.google.com/goto?url=CAESone&gsessionid=s": "https://www.yelp.com/search?cflt=plumbing",
		"https://www.google.com/goto?url=CAEStwo&gsessionid=s": "https://www.abacusplumbing.com/",
	}
	ctx, app := newTestCtx(t, plat)

	outAny, err := app.toolSearch(ctx, map[string]any{"query": "plumbers", "cache": "bypass"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	out := outAny.(map[string]any)
	results := out["results"].([]searchResult)
	if len(results) != 3 {
		t.Fatalf("results=%#v, want 3", results)
	}
	want := []string{"https://www.yelp.com/search?cflt=plumbing", "https://www.abacusplumbing.com/", "https://direct.example/page"}
	for i, r := range results {
		if r.URL != want[i] || r.URLExact != nil || r.Rank != i+1 {
			t.Fatalf("result %d = %#v, want exact %s", i, r, want[i])
		}
	}
	if results[0].Title != "The best plumbers in Austin" {
		t.Fatalf("title=%q", results[0].Title)
	}
	if got := countCalls(plat, "computer", "browser_extract"); got != 1 {
		t.Fatalf("browser_extract calls=%d, want no HTML copy when live results exist", got)
	}
	if out["partial"] != nil {
		t.Fatalf("complete search marked partial: %#v", out["warning"])
	}
	extraction := out["search_extraction"].(map[string]any)
	if extraction["method"] != "live_results" || extraction["found"] != 3 || extraction["returned"] != 3 || extraction["exact"] != 3 {
		t.Fatalf("search_extraction=%#v", extraction)
	}
}

// Google can keep an opaque link on its own page instead of redirecting.
// The result is still returned, with the displayed site and url_exact=false.
func TestSearchKeepsGoogleResultWhoseLinkDoesNotResolve(t *testing.T) {
	shortenGoogleLiveTimers(t)
	plat := newFakePlatform()
	plat.searchExtractResponses = []map[string]any{{"text": "Dental offices in Denver are listed here"}}
	plat.liveAnchors = []map[string]any{
		liveAnchor("/goto?url=CAESstuck&gsessionid=s", "Denver Health dental\n\nDenver Health\nhttps://www.denverhealth.org › Services › Dental Care"),
		liveAnchor("/goto?url=CAESok&gsessionid=s", "TC Dental\n\ntcdentaldenver.com\nhttps://www.tcdentaldenver.com"),
		liveAnchor("/goto?url=CAESnosite&gsessionid=s", "Plumber recommendations\n\nReddit\n50+ comments · 2 years ago"),
	}
	plat.liveFound = 4
	plat.gotoTargets = map[string]string{"https://www.google.com/goto?url=CAESok&gsessionid=s": "https://www.tcdentaldenver.com/"}
	ctx, app := newTestCtx(t, plat)

	outAny, err := app.toolSearch(ctx, map[string]any{"query": "dental office Denver", "cache": "bypass"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	out := outAny.(map[string]any)
	results := out["results"].([]searchResult)
	if len(results) != 2 {
		t.Fatalf("results=%#v, want 2", results)
	}
	if r := results[0]; r.URL != "https://www.denverhealth.org/" || r.URLExact == nil || *r.URLExact || r.Confidence != "low" {
		t.Fatalf("unresolved result=%#v, want displayed site with url_exact=false", r)
	}
	if r := results[1]; r.URL != "https://www.tcdentaldenver.com/" || r.URLExact != nil {
		t.Fatalf("resolved result=%#v", r)
	}
	if out["partial"] != true || !strings.Contains(out["warning"].(string), "4 organic results were on the page, 2 returned") {
		t.Fatalf("partial=%v warning=%v", out["partial"], out["warning"])
	}
	resolution := out["redirect_resolution"].(googleResolutionReport)
	if resolution.Attempted != 3 || resolution.Resolved != 1 || resolution.Failed != 2 {
		t.Fatalf("resolution=%#v", resolution)
	}
	extraction := out["search_extraction"].(map[string]any)
	if extraction["approximate"] != 1 || extraction["dropped"] != 1 {
		t.Fatalf("search_extraction=%#v", extraction)
	}
}

func TestGoogleLiveResolutionStopsAtBudgetAndResolvesLinksWithoutFallbackFirst(t *testing.T) {
	shortenGoogleLiveTimers(t)
	googleLiveResolveBudget = 50 * time.Millisecond
	read := &googleLiveRead{found: 3, candidates: []googleSearchCandidate{
		{rawURL: "https://www.google.com/goto?url=a", title: "A", opaque: true, displayURL: "https://a.example/"},
		{rawURL: "https://www.google.com/goto?url=b", title: "B", opaque: true},
		{rawURL: "https://www.google.com/goto?url=c", title: "C", opaque: true, displayURL: "https://c.example/"},
	}}
	var order []string
	results, report, live := resolveGoogleLiveCandidates(read, 10, func(rawURL string, _ time.Duration) (string, error) {
		order = append(order, rawURL[len(rawURL)-1:])
		if len(order) == 1 {
			return "https://b.example/exact", nil
		}
		time.Sleep(60 * time.Millisecond)
		return "", errors.New("slow")
	})
	if strings.Join(order, "") != "ba" {
		t.Fatalf("resolution order=%v, want the link without a displayed site first and the budget to stop the third", order)
	}
	if report.Attempted != 2 || report.Resolved != 1 || report.Failed != 1 || report.Skipped != 1 {
		t.Fatalf("report=%#v", report)
	}
	if len(results) != 3 || results[0].URL != "https://a.example/" || results[1].URL != "https://b.example/exact" || results[2].URLExact == nil {
		t.Fatalf("results=%#v", results)
	}
	if live.Exact != 1 || live.Approximate != 2 || live.Returned != 3 {
		t.Fatalf("live=%#v", live)
	}
}

func TestGoogleDisplayedSite(t *testing.T) {
	for text, want := range map[string]string{
		"Title\n\nYelp\nhttps://www.yelp.com › Home Services › Plumbing": "https://www.yelp.com/",
		"Title\n\nsite\nhttps://WWW.Example.com":                         "https://www.example.com/",
		"Title\n\nReddit\n50+ comments · 2 years ago":                    "",
		"Title\n\nGoogle\nhttps://support.google.com › websearch":        "",
		"Title\nhttps://localhost › admin":                               "",
	} {
		if got := googleDisplayedSite(text); got != want {
			t.Errorf("googleDisplayedSite(%q)=%q, want %q", text, got, want)
		}
	}
}
