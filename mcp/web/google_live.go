package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Google result pages put megabytes of AI Overview markup and inline images
// in front of the first organic result, so a size-capped HTML copy ends
// before the results. The live path below asks Computer for the organic
// result anchors only, and resolves Google's opaque /goto links by
// navigating the same browser session: a separate HTTP client gets an
// interstitial page instead of a redirect.

// googleOrganicAnchorSelector matches result headings' anchors outside the
// sponsored and hidden containers, mirroring googleOrganicHTMLLinks.
const googleOrganicAnchorSelector = `a:has(h3):not(#tads a, #tadsb a, [data-text-ad] a, [data-ta-slot] a, [id^="google_ads"] a, [aria-hidden="true"] a, [data-text-ad], [data-ta-slot], [aria-hidden="true"])`

var (
	// The whole search answers inside one cross-app call, so in-session
	// resolution gets a small total budget; what is left over falls back to
	// the site Google displays under the title.
	googleLiveResolveBudget = 12 * time.Second
	googleLiveLinkTimeout   = 5 * time.Second
	googleLivePollInterval  = 400 * time.Millisecond
)

type computerElement struct {
	Text       string            `json:"text"`
	Attributes map[string]string `json:"attributes"`
}

type computerReadElementResult struct {
	Count             int               `json:"count"`
	CurrentURL        string            `json:"current_url"`
	Elements          []computerElement `json:"elements"`
	ElementsTruncated bool              `json:"elements_truncated"`
}

type googleLiveRead struct {
	candidates []googleSearchCandidate
	// found is the number of organic result anchors on the live page, which
	// can exceed the number Computer returns in one read.
	found     int
	truncated bool
}

// googleLiveReport describes how complete a live read was.
type googleLiveReport struct {
	Found       int `json:"found"`
	Returned    int `json:"returned"`
	Exact       int `json:"exact"`
	Approximate int `json:"approximate"`
	Dropped     int `json:"dropped"`
}

func (a *App) readElements(ctx *sdk.AppCtx, sessionID, selector string, visibleOnly bool) (*computerReadElementResult, error) {
	var out computerReadElementResult
	err := ctx.PlatformAPI().CallAppResult("computer", "computer_use", withProjectID(ctx, map[string]any{
		"session_id":     sessionID,
		"action":         "read_element",
		"selector":       selector,
		"all":            true,
		"include_hidden": !visibleOnly,
	}), &out)
	if err != nil {
		return nil, fmt.Errorf("computer.read_element: %w", err)
	}
	return &out, nil
}

// readGoogleLiveResults reads the organic result anchors from the open
// results page. It returns no candidates, and no error, when the page has
// none or the backend cannot read elements; the caller then falls back to
// the HTML copy.
func (a *App) readGoogleLiveResults(ctx *sdk.AppCtx, sessionID, base string) (*googleLiveRead, error) {
	anchors, err := a.readElements(ctx, sessionID, googleOrganicAnchorSelector, true)
	if err != nil {
		return nil, err
	}
	read := &googleLiveRead{found: anchors.Count, truncated: anchors.ElementsTruncated}
	if len(anchors.Elements) == 0 {
		return read, nil
	}
	// Headings are read separately so a title never picks up the site name
	// or address lines; they pair with anchors only when the counts agree.
	var titles []string
	if headings, err := a.readElements(ctx, sessionID, googleOrganicAnchorSelector+" h3", true); err == nil &&
		headings.Count == anchors.Count && len(headings.Elements) == len(anchors.Elements) {
		for _, heading := range headings.Elements {
			titles = append(titles, cleanText(heading.Text))
		}
	}
	base = firstNonEmpty(anchors.CurrentURL, base, "https://www.google.com/")
	seen := map[string]bool{}
	for i, el := range anchors.Elements {
		href := absoluteURL(base, el.Attributes["href"])
		if href == "" || seen[href] {
			continue
		}
		seen[href] = true
		title := firstLine(el.Text)
		if i < len(titles) && titles[i] != "" {
			title = titles[i]
		}
		if title == "" {
			continue
		}
		decoded := decodeGoogleURL(href)
		if isGoogleNavigationOrAdLink(title, href) || isGoogleNavigationOrAdLink(title, decoded) {
			continue
		}
		display := googleDisplayedSite(el.Text)
		switch {
		case isLikelyGoogleResultURL(decoded):
			read.candidates = append(read.candidates, googleSearchCandidate{
				rawURL: href, targetURL: canonicalResultURL(decoded),
				title: cleanGoogleResultTitle(title, decoded), displayURL: display,
			})
		case isOpaqueGoogleRedirect(href):
			read.candidates = append(read.candidates, googleSearchCandidate{
				rawURL: href, title: title, opaque: true, displayURL: display,
			})
		}
	}
	return read, nil
}

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if line = cleanText(line); line != "" {
			return line
		}
	}
	return ""
}

// googleDisplayedSite returns the site root Google prints under a result
// title ("https://www.example.com › Services › Care"). The breadcrumb is
// not a real path, so only the scheme and host are kept.
func googleDisplayedSite(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "https://") && !strings.HasPrefix(line, "http://") {
			continue
		}
		if i := strings.Index(line, "›"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		u, err := url.Parse(fields[0])
		if err != nil || u.Hostname() == "" || !strings.Contains(u.Hostname(), ".") {
			continue
		}
		site := u.Scheme + "://" + strings.ToLower(u.Host) + "/"
		if isLikelyGoogleResultURL(site) {
			return site
		}
	}
	return ""
}

// resolveGoogleLiveResults turns live candidates into results. Opaque links
// are resolved in the browser session, those without a displayed site
// first because they have no fallback. A link that cannot be resolved in
// time is still returned with the displayed site and url_exact=false.
func (a *App) resolveGoogleLiveResults(ctx *sdk.AppCtx, sessionID string, read *googleLiveRead, limit int) ([]searchResult, googleResolutionReport, googleLiveReport) {
	return resolveGoogleLiveCandidates(read, limit, func(rawURL string, timeout time.Duration) (string, error) {
		return a.resolveGoogleRedirectInSession(ctx, sessionID, rawURL, timeout)
	})
}

func resolveGoogleLiveCandidates(read *googleLiveRead, limit int, resolve func(rawURL string, timeout time.Duration) (string, error)) ([]searchResult, googleResolutionReport, googleLiveReport) {
	candidates := read.candidates
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	report := googleResolutionReport{}
	resolved := make(map[int]string)
	deadline := time.Now().Add(googleLiveResolveBudget)
	order := make([]int, 0, len(candidates))
	for _, wantFallback := range []bool{false, true} {
		for i, c := range candidates {
			if c.opaque && (c.displayURL != "") == wantFallback {
				order = append(order, i)
			}
		}
	}
	for _, i := range order {
		remaining := time.Until(deadline)
		if remaining < googleLivePollInterval {
			report.Skipped++
			continue
		}
		timeout := googleLiveLinkTimeout
		if remaining < timeout {
			timeout = remaining
		}
		report.Attempted++
		target, err := resolve(candidates[i].rawURL, timeout)
		if err != nil {
			report.Failed++
			if len(report.Failures) < 8 {
				report.Failures = append(report.Failures, err.Error())
			}
			continue
		}
		report.Resolved++
		resolved[i] = target
	}

	live := googleLiveReport{Found: read.found}
	out := make([]searchResult, 0, len(candidates))
	seen := map[string]bool{}
	for i, c := range candidates {
		href, exact := c.targetURL, true
		if c.opaque {
			href = resolved[i]
			if href == "" {
				href, exact = c.displayURL, false
			}
		}
		title := cleanGoogleResultTitle(c.title, href)
		if href == "" || title == "" || !isLikelyGoogleResultURL(href) || seen[href] {
			live.Dropped++
			continue
		}
		seen[href] = true
		result := searchResult{
			Title: truncateString(title, 240), URL: href, Source: "google",
			Rank: len(out) + 1, Confidence: "medium",
		}
		if exact {
			live.Exact++
		} else {
			notExact := false
			result.URLExact = &notExact
			result.Confidence = "low"
			live.Approximate++
		}
		out = append(out, result)
	}
	live.Returned = len(out)
	return out, report, live
}

// resolveGoogleRedirectInSession opens an opaque Google result link in the
// search's own browser session and waits for it to leave Google.
func (a *App) resolveGoogleRedirectInSession(ctx *sdk.AppCtx, sessionID, rawURL string, timeout time.Duration) (string, error) {
	if !isOpaqueGoogleRedirect(rawURL) {
		return "", errors.New("google redirect is not an opaque Google result")
	}
	if err := validateBrowserTarget(ctx, rawURL); err != nil {
		return "", fmt.Errorf("google redirect target rejected: %w", err)
	}
	deadline := time.Now().Add(timeout)
	var nav struct {
		CurrentURL string `json:"current_url"`
	}
	navErr := ctx.PlatformAPI().CallAppResult("computer", "computer_use", withProjectID(ctx, map[string]any{
		"session_id": sessionID, "action": "navigate", "url": rawURL, "observation": "none",
	}), &nav)
	current := nav.CurrentURL
	for {
		if isLikelyGoogleResultURL(current) {
			destination := canonicalResultURL(current)
			if err := validateBrowserTarget(ctx, destination); err != nil {
				return "", fmt.Errorf("google redirect destination rejected: %w", err)
			}
			return destination, nil
		}
		if !time.Now().Add(googleLivePollInterval).Before(deadline) {
			break
		}
		time.Sleep(googleLivePollInterval)
		page, err := a.readElements(ctx, sessionID, "html", false)
		if err != nil {
			return "", fmt.Errorf("resolve Google redirect in browser: %w", err)
		}
		current = page.CurrentURL
	}
	if navErr != nil {
		return "", fmt.Errorf("resolve Google redirect in browser: %w", navErr)
	}
	return "", errors.New("Google redirect did not leave Google in time")
}
