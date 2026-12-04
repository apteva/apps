package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// buildSource creates a database at migration 011 (the 0.7.2 schema) and
// records the migrations the way the app-sdk runner does.
func buildSource(t *testing.T, path string, seed string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	files, _ := filepath.Glob("../../migrations/*.sql")
	sort.Strings(files)
	if _, err := db.Exec(`CREATE TABLE _migrations (name TEXT PRIMARY KEY, applied_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f, "012_") {
			break
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if _, err := db.Exec(`INSERT INTO _migrations VALUES (?, '2026-01-01')`, filepath.Base(f)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(seed); err != nil {
		t.Fatalf("seed %s: %v", path, err)
	}
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestMergeThreeInstallsThenShare(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "79.db"), filepath.Join(dir, "101.db"), filepath.Join(dir, "104.db")
	// Install 79: US/en is location 1, FR/fr is 2.
	buildSource(t, a, `
INSERT INTO seo_locations (id, provider, search_engine, location_code, location_name, country_iso, language_code) VALUES
 (1,'dataforseo','google',2840,'United States','US','en'), (2,'dataforseo','google',2250,'France','FR','fr');
INSERT INTO keywords (id, project_id, text, location_id, country_iso, language_iso, search_engine) VALUES
 (10,'pA','mcp server for ai agents',1,'US','en','google'), (11,'pA','tights',2,'FR','fr','google');
INSERT INTO domains (id, project_id, host, default_location_id) VALUES (20,'pA','example.com',1);
INSERT INTO keyword_metrics (id, keyword_id, location_id, provider, ts, volume, difficulty) VALUES (30,10,1,'dataforseo',100,500,40);
INSERT INTO rankings (domain_id, keyword_id, location_id, provider, ts, rank, rank_url, device, observed_date) VALUES (20,10,1,'dataforseo',100,3,'https://example.com/a','desktop','2026-11-01');
INSERT INTO ranking_observations (domain_id, location_id, provider, device, ts, observed_date, result_count) VALUES (20,1,'dataforseo','desktop',100,'2026-11-01',1);
INSERT INTO search_entities (id, project_id, search_engine, entity_type, identifier) VALUES (40,'pA','google','page','https://crewai.com/');
INSERT INTO search_serp_snapshots (id, project_id, search_engine, keyword_id, keyword_text, location_id, provider, ts) VALUES (50,'pA','google',10,'mcp server for ai agents',1,'dataforseo',100);
INSERT INTO search_serp_results (snapshot_id, entity_id, rank, result_type, url, identifier) VALUES (50,40,1,'organic','https://crewai.com/','https://crewai.com/');
`)
	// Install 101: same US/en location but id 7, plus Germany as id 1.
	buildSource(t, b, `
INSERT INTO seo_locations (id, provider, search_engine, location_code, location_name, country_iso, language_code) VALUES
 (1,'dataforseo','google',2276,'Germany','DE','de'), (7,'dataforseo','google',2840,'United States','US','en');
INSERT INTO keywords (id, project_id, text, location_id, country_iso, language_iso, search_engine) VALUES
 (10,'pB','mcp server for ai agents',7,'US','en','google'), (12,'pB','agent framework',1,'DE','de','google');
INSERT INTO keyword_metrics (id, keyword_id, location_id, provider, ts, volume, difficulty) VALUES (30,10,7,'dataforseo',200,520,41), (31,12,1,'dataforseo',200,90,10);
INSERT INTO keyword_volume_history (keyword_id, location_id, provider, year, month, volume) VALUES (12,1,'dataforseo',2026,10,80);
INSERT INTO search_entities (id, project_id, search_engine, entity_type, identifier) VALUES (40,'pB','google','page','https://crewai.com/');
INSERT INTO search_serp_snapshots (id, project_id, search_engine, keyword_id, keyword_text, location_id, provider, ts) VALUES (50,'pB','google',10,'mcp server for ai agents',7,'dataforseo',200);
INSERT INTO search_serp_results (snapshot_id, entity_id, rank, result_type, url, identifier) VALUES (50,40,1,'organic','https://crewai.com/','https://crewai.com/');
INSERT INTO keyword_metric_jobs (id, project_id, provider, search_engine, location_id, status, phase, total_keywords, completed_keywords, incomplete_keywords, created_at, updated_at) VALUES (60,'pB','dataforseo','google',1,'completed','done',1,1,0,1,1);
INSERT INTO keyword_metric_job_items (job_id, keyword_id, metric_snapshot_id, volume_done, difficulty_done, updated_at) VALUES (60,12,31,1,1,1);
`)
	// Install 104: nothing but a YouTube keyword at a location the others lack.
	buildSource(t, c, `
INSERT INTO seo_locations (id, provider, search_engine, location_code, location_name, country_iso, language_code) VALUES
 (3,'dataforseo','youtube',2840,'United States','US','en');
INSERT INTO keywords (id, project_id, text, location_id, country_iso, language_iso, search_engine) VALUES (10,'pC','saas onboarding',3,'US','en','youtube');
`)

	out := filepath.Join(dir, "merged.db")
	report, err := Merge(Options{Sources: []string{a, b, c}, Output: out, ProjectMap: map[string]string{"pC": "local-c"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Migrations) != 11 {
		t.Fatalf("migrations = %v", report.Migrations)
	}
	db, err := sql.Open("sqlite", "file:"+out)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if got := count(t, db, `SELECT COUNT(*) FROM seo_locations`); got != 4 {
		t.Fatalf("locations = %d, want 4 (US/en matched across installs)", got)
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keywords`); got != 5 {
		t.Fatalf("keywords = %d, want 5", got)
	}
	// Base keeps its ids; others follow their location by natural key.
	if got := count(t, db, `SELECT COUNT(*) FROM keywords WHERE id = 10 AND project_id = 'pA'`); got != 1 {
		t.Fatal("base keyword id changed")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keywords k JOIN seo_locations l ON l.id = k.location_id
		WHERE k.project_id = 'pB' AND k.text = 'mcp server for ai agents' AND l.location_code = 2840 AND l.language_code = 'en'`); got != 1 {
		t.Fatal("pB keyword lost its US/en location")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keywords k JOIN seo_locations l ON l.id = k.location_id
		WHERE k.project_id = 'pB' AND k.text = 'agent framework' AND l.country_iso = 'DE'`); got != 1 {
		t.Fatal("pB keyword lost its DE location")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keywords WHERE project_id = 'local-c'`); got != 1 {
		t.Fatal("project map not applied")
	}
	// Children follow their remapped parents.
	if got := count(t, db, `SELECT COUNT(*) FROM keyword_metric_job_items ji
		JOIN keyword_metrics m ON m.id = ji.metric_snapshot_id
		JOIN keywords k ON k.id = ji.keyword_id AND k.id = m.keyword_id
		JOIN keyword_metric_jobs j ON j.id = ji.job_id AND j.project_id = 'pB'
		WHERE k.text = 'agent framework'`); got != 1 {
		t.Fatal("job item not linked to its job, keyword and metric snapshot")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM search_serp_results r
		JOIN search_serp_snapshots s ON s.id = r.snapshot_id
		JOIN search_entities e ON e.id = r.entity_id AND e.project_id = s.project_id`); got != 2 {
		t.Fatal("SERP results not linked to their own project's snapshot and entity")
	}

	// Timestamps keep their stored text, so date functions still work.
	if got := count(t, db, `SELECT COUNT(*) FROM keywords WHERE strftime('%s', created_at) IS NULL`); got != 0 {
		t.Fatalf("%d keywords have unparseable created_at after merge", got)
	}

	// Now boot it the way the global install will: run 012.
	body, err := os.ReadFile("../../migrations/012_shared_market_data.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(body)); err != nil {
		t.Fatalf("012 on merged db: %v", err)
	}
	if got := count(t, db, `SELECT COUNT(*) FROM seo_terms WHERE text = 'mcp server for ai agents'`); got != 1 {
		t.Fatalf("shared keyword terms = %d, want 1", got)
	}
	if got := count(t, db, `SELECT COUNT(DISTINCT term_id) FROM keywords WHERE text = 'mcp server for ai agents'`); got != 1 {
		t.Fatal("both projects' keyword should point at one term")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keyword_metrics m JOIN seo_terms t ON t.id = m.term_id WHERE t.text = 'mcp server for ai agents'`); got != 2 {
		t.Fatalf("metrics for the shared term = %d, want both snapshots", got)
	}
	if got := count(t, db, `SELECT COUNT(*) FROM keywords WHERE term_id IS NULL`); got != 0 {
		t.Fatal("keyword without term after 012")
	}
	if got := count(t, db, `SELECT COUNT(*) FROM pragma_foreign_key_check`); got != 0 {
		t.Fatal("foreign key errors after 012")
	}
}

func TestMergeRefusesMixedVersionsAndSharedProjects(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.db"), filepath.Join(dir, "b.db")
	loc := `INSERT INTO seo_locations (id, provider, search_engine, location_code, location_name, language_code) VALUES (1,'dataforseo','google',2840,'US','en');`
	buildSource(t, a, loc+`INSERT INTO keywords (project_id, text, location_id, country_iso, language_iso) VALUES ('p', 'x', 1, 'US', 'en')`)
	buildSource(t, b, loc+`INSERT INTO keywords (project_id, text, location_id, country_iso, language_iso) VALUES ('p', 'y', 1, 'US', 'en')`)
	if _, err := Merge(Options{Sources: []string{a, b}, Output: filepath.Join(dir, "o.db")}); err == nil || !strings.Contains(err.Error(), "appears in both") {
		t.Fatalf("shared project: err = %v", err)
	}
	db, _ := sql.Open("sqlite", "file:"+b)
	db.Exec(`DELETE FROM _migrations WHERE name LIKE '011%'`)
	db.Exec(`UPDATE keywords SET project_id = 'q'`)
	db.Close()
	if _, err := Merge(Options{Sources: []string{a, b}, Output: filepath.Join(dir, "o2.db")}); err == nil || !strings.Contains(err.Error(), "same version") {
		t.Fatalf("mixed versions: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "o2.db")); err == nil {
		t.Fatal("output written despite refusal")
	}
}
