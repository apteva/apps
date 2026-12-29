package main

import (
	"database/sql"
	"net"
	"net/url"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	"golang.org/x/net/publicsuffix"
)

func referrer(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if net.ParseIP(host) != nil {
		return host
	}
	if root, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return root
	}
	return host
}

// Backfill derived fields in bounded transactions. Updating derived columns
// does not fire the loss or discovery triggers.
func indexLegacyLinks(db *sql.DB) error {
	var last int64
	for {
		rows, err := db.Query("SELECT id,source_url,dest_url FROM backlinks WHERE id>? AND referring_domain IS NULL ORDER BY id LIMIT 500", last)
		if err != nil {
			return err
		}
		type item struct {
			id       int64
			src, dst string
		}
		batch := []item{}
		for rows.Next() {
			var b item
			if err = rows.Scan(&b.id, &b.src, &b.dst); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, b)
			last = b.id
		}
		rows.Close()
		if err = rows.Err(); err != nil || len(batch) == 0 {
			return err
		}
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		for _, b := range batch {
			if _, err = tx.Exec("UPDATE backlinks SET referring_domain=?,target_page=? WHERE id=?", referrer(b.src), normalizeTrackingURL(b.dst), b.id); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
}

func backlinkTools() []sdk.Tool {
	integer := map[string]any{"type": "integer", "minimum": 1}
	text := map[string]any{"type": "string"}
	makeTool := func(name, desc string, props map[string]any, required ...string) sdk.Tool {
		props["domain_id"] = integer
		if name != "backlink_status" {
			props["provider"] = map[string]any{"type": "string", "enum": []string{"dataforseo", "yepapi"}}
			props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100}
			props["offset"] = map[string]any{"type": "integer", "minimum": 0}
		}
		return sdk.Tool{Name: name, Description: desc, InputSchema: schemaObject(props, append([]string{"domain_id"}, required...)),
			Handler: func(ctx *sdk.AppCtx, args map[string]any) (any, error) {
				db := ctx.AppReadDB()
				d, err := getDomain(db, projectScopeFromArgs(ctx, args), toInt64(args["domain_id"]))
				if err != nil {
					return nil, err
				}
				if name == "backlink_status" {
					return backlinkStatus(db, d)
				}
				provider, err := cachedProviderFromArgs(ctx, args)
				if err != nil {
					return nil, err
				}
				if provider == "" {
					provider = "dataforseo"
				}
				limit := int(toInt64(args["limit"]))
				if limit <= 0 {
					limit = 20
				}
				limit = min(limit, 100)
				offset := max(0, int(toInt64(args["offset"])))
				page := strArg(args, "page_url", "")
				if page != "" {
					if !validLinkTarget(page, d) {
						return nil, invalidInputf("page_url must be an absolute URL on the tracked domain")
					}
					page = normalizeTrackingURL(page)
				}
				switch name {
				case "backlink_events":
					return linkEvents(db, d, provider, page, toInt64(args["since"]), limit, offset)
				case "backlink_referring_domains":
					return linkSources(db, d, provider, page, limit, offset)
				default:
					other, err := getDomain(db, d.ProjectID, toInt64(args["competitor_domain_id"]))
					if err != nil {
						return nil, err
					}
					return linkGaps(db, d, other, provider, page, strArg(args, "competitor_page_url", ""), limit, offset)
				}
			}}
	}
	return []sdk.Tool{
		makeTool("backlink_status", "Read DataForSEO import coverage, refresh policy, monthly charges and holds. No provider call.", map[string]any{}),
		makeTool("backlink_events", "Observed discoveries, losses and recoveries in the cache. Optional since (Unix seconds), page_url, provider, limit and offset. No provider call.", map[string]any{"since": integer, "page_url": text}),
		makeTool("backlink_referring_domains", "Group active cached links by registrable referring domain. Optional page_url, provider, limit and offset. No provider call.", map[string]any{"page_url": text}),
		makeTool("backlink_gaps", "Prioritize article improvements by missing referring domains against another tracked domain. Compares shared Google keywords or supply both page_url and competitor_page_url. Check coverage before relying on gaps. Cached only.", map[string]any{"competitor_domain_id": integer, "page_url": text, "competitor_page_url": text}, "competitor_domain_id"),
	}
}

func validLinkTarget(raw string, d *Domain) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	h := normaliseHost(raw)
	return h == d.Host || strings.HasSuffix(h, "."+d.Host)
}

func linkEvents(db *sql.DB, d *Domain, provider, page string, since int64, limit, offset int) (any, error) {
	rows, err := db.Query(`SELECT e.id,e.event,e.observed_at,b.source_url,b.dest_url,b.anchor
 FROM backlink_events e JOIN backlinks b ON b.id=e.backlink_id
 WHERE e.host_id=? AND e.provider=? AND e.observed_at>=? AND (?='' OR b.target_page=?)
 ORDER BY e.id DESC LIMIT ? OFFSET ?`, d.HostID, provider, since, page, page, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, at int64
		var event, source, target, anchor string
		if err = rows.Scan(&id, &event, &at, &source, &target, &anchor); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"id": id, "event": event, "observed_at": at, "source_url": source, "dest_url": target, "anchor": anchor})
	}
	return map[string]any{"provider": provider, "items": items}, rows.Err()
}

func linkSources(db *sql.DB, d *Domain, provider, page string, limit, offset int) (any, error) {
	rows, err := db.Query(`SELECT referring_domain,count(*),count(DISTINCT target_page),
 sum(CASE WHEN is_dofollow=1 THEN 1 ELSE 0 END),min(source_url),count(*) OVER()
 FROM backlinks WHERE host_id=? AND provider=? AND is_lost=0 AND referring_domain<>'' AND (?='' OR target_page=?)
 GROUP BY referring_domain ORDER BY 2 DESC,1 LIMIT ? OFFSET ?`, d.HostID, provider, page, page, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var total int
	items := []map[string]any{}
	for rows.Next() {
		var domain, source string
		var links, pages, follow int
		if err = rows.Scan(&domain, &links, &pages, &follow, &source, &total); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{"domain": domain, "links": links, "pages": pages, "follow": follow, "example_url": source})
	}
	return map[string]any{"provider": provider, "items": items, "total": total}, rows.Err()
}

type gapPair struct {
	Keyword      string   `json:"keyword,omitempty"`
	Location     int64    `json:"location_id,omitempty"`
	Device       string   `json:"device,omitempty"`
	Page         string   `json:"page_url"`
	Competitor   string   `json:"competitor_page_url"`
	Rank         int      `json:"rank,omitempty"`
	OtherRank    int      `json:"competitor_rank,omitempty"`
	Sources      int      `json:"referring_domains"`
	OtherSources int      `json:"competitor_referring_domains"`
	Missing      int      `json:"missing_count"`
	Examples     []string `json:"missing_domains"`
}

// Pair only pages ranking for the same term, location, provider and device.
// Prefer the latest shared SERP over separate domain observations.
func matchedPages(db *sql.DB, d, other *Domain, provider string) ([]gapPair, error) {
	rows, err := db.Query(`WITH visible AS (`+projectVisibleTermsSQL+`),
 snapshots AS (SELECT s.*,row_number() OVER(PARTITION BY term_id,location_id,device ORDER BY ts DESC,id DESC) AS seq
 FROM search_serp_snapshots s WHERE s.provider=? AND s.search_engine='google' AND s.term_id IN (SELECT term_id FROM visible)),
 observations AS (SELECT host_id,location_id,device,max(observed_date) day FROM ranking_observations
 WHERE host_id IN (?,?) AND provider=? GROUP BY host_id,location_id,device)
 SELECT s.term_id,s.keyword_text,s.location_id,s.device,r.url,r.rank,0 AS priority FROM snapshots s
 JOIN search_serp_results r ON r.snapshot_id=s.id WHERE s.seq=1 AND r.rank>0 AND r.url<>''
 UNION ALL
 SELECT r.term_id,k.text,r.location_id,r.device,r.rank_url,r.rank,1 FROM rankings r
 JOIN observations o ON r.host_id=o.host_id AND r.location_id=o.location_id AND r.device=o.device AND r.observed_date=o.day
 JOIN keywords k ON k.term_id=r.term_id AND k.project_id=? AND k.search_engine='google'
 WHERE r.provider=? AND r.rank>0 AND r.rank_url<>'' AND NOT EXISTS
 (SELECT 1 FROM snapshots s WHERE s.seq=1 AND s.term_id=r.term_id AND s.location_id=r.location_id AND s.device=r.device)
 ORDER BY 1,3,4,7,6,5`, d.ProjectID, d.ProjectID, provider, d.HostID, other.HostID, provider, d.ProjectID, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pairs := []gapPair{}
	var current gapPair
	var lastTerm int64
	for rows.Next() {
		var term, location int64
		var kw, device, raw string
		var rank, priority int
		if err = rows.Scan(&term, &kw, &location, &device, &raw, &rank, &priority); err != nil {
			return nil, err
		}
		if term != lastTerm || location != current.Location || device != current.Device {
			current = gapPair{Keyword: kw, Location: location, Device: device}
			lastTerm = term
		}
		if current.Page != "" && current.Competitor != "" {
			continue
		}
		if current.Page == "" && validLinkTarget(raw, d) {
			current.Page = normalizeTrackingURL(raw)
			current.Rank = rank
		} else if current.Competitor == "" && validLinkTarget(raw, other) {
			current.Competitor = normalizeTrackingURL(raw)
			current.OtherRank = rank
		}
		if current.Page != "" && current.Competitor != "" && current.Page != current.Competitor {
			pairs = append(pairs, current)
		}
	}
	return pairs, rows.Err()
}

func gapCoverage(db *sql.DB, d *Domain, provider string) (map[string]any, error) {
	status := map[string]any{"domain_id": d.ID, "status": "unverified", "complete": false}
	if provider != "dataforseo" {
		return status, nil
	}
	r, err := latestLinkRun(db, d)
	if err != nil || r.ID == 0 {
		return status, err
	}
	status["status"] = r.Status
	status["fetched"] = r.Fetched
	status["total"] = r.Total
	status["updated_at"] = r.Updated
	status["complete"] = r.Status == "complete"
	status["stale"] = time.Since(time.Unix(r.Updated, 0)) > defaultFetchMaxAge[fetchKindBacklinks]
	return status, nil
}

func linkGaps(db *sql.DB, d, other *Domain, provider, page, competitor string, limit, offset int) (any, error) {
	if d.HostID == other.HostID {
		return nil, invalidInputf("choose two different tracked domains")
	}
	var pairs []gapPair
	var err error
	if page != "" || competitor != "" {
		if !validLinkTarget(page, d) || !validLinkTarget(competitor, other) {
			return nil, invalidInputf("supply both page URLs on their respective tracked domains")
		}
		pairs = []gapPair{{Page: normalizeTrackingURL(page), Competitor: normalizeTrackingURL(competitor)}}
	} else {
		pairs, err = matchedPages(db, d, other, provider)
		if err != nil {
			return nil, err
		}
	}
	own, err := gapCoverage(db, d, provider)
	if err != nil {
		return nil, err
	}
	rival, err := gapCoverage(db, other, provider)
	if err != nil {
		return nil, err
	}
	// Use the page index; cache repeated page pairs across terms. Keep a
	// bounded sample for editorial tools even when thousands of sites link.
	type pageKey struct{ a, b string }
	scores := map[pageKey]gapPair{}
	for i := range pairs {
		p := &pairs[i]
		key := pageKey{p.Page, p.Competitor}
		if cached, ok := scores[key]; ok {
			p.Sources, p.OtherSources, p.Missing, p.Examples = cached.Sources, cached.OtherSources, cached.Missing, cached.Examples
			continue
		}
		rows, e := db.Query(`WITH a AS (SELECT DISTINCT referring_domain AS site FROM backlinks WHERE host_id=? AND provider=? AND is_lost=0 AND target_page=? AND referring_domain<>''),
    b AS (SELECT DISTINCT referring_domain AS site FROM backlinks WHERE host_id=? AND provider=? AND is_lost=0 AND target_page=? AND referring_domain<>''),
    missing AS (SELECT site FROM b EXCEPT SELECT site FROM a)
    SELECT (SELECT count(*) FROM a),(SELECT count(*) FROM b),(SELECT count(*) FROM missing),site FROM (SELECT 1) LEFT JOIN (SELECT site FROM missing ORDER BY site LIMIT 20) ON true`,
			d.HostID, provider, p.Page, other.HostID, provider, p.Competitor)
		if e != nil {
			return nil, e
		}
		p.Examples = []string{}
		for rows.Next() {
			var site sql.NullString
			if e = rows.Scan(&p.Sources, &p.OtherSources, &p.Missing, &site); e != nil {
				rows.Close()
				return nil, e
			}
			if site.Valid {
				p.Examples = append(p.Examples, site.String)
			}
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return nil, e
		}
		scores[key] = *p
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		if a.Missing != b.Missing {
			return a.Missing > b.Missing
		}
		return a.Rank-a.OtherRank > b.Rank-b.OtherRank
	})
	total := len(pairs)
	offset = min(offset, total)
	return map[string]any{"provider": provider, "coverage": own, "competitor_coverage": rival, "items": pairs[offset:min(total, offset+limit)], "total": total,
		"basis": "Active cached links. Missing means absent from the cache. Up to 20 example domains per pair. Check coverage and freshness before prioritizing."}, nil
}
