package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// A query that names a missing index fails, so every index named in the code
// must exist after the migrations, and the ones restored at startup must be the
// ones the migrations create.
func TestNamedQueryIndexesExist(t *testing.T) {
	a, ctx := withTelephonyTestContext(t, &answerPlatform{})
	definition := func(name string) (sql string) {
		_ = ctx.AppDB().QueryRow(`SELECT COALESCE(sql,'automatic') FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&sql)
		return strings.Join(strings.Fields(strings.ReplaceAll(sql, ", ", ",")), " ")
	}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`INDEXED BY (\w+)`)
	found := 0
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		source, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range named.FindAllStringSubmatch(string(source), -1) {
			found++
			if definition(match[1]) == "" {
				t.Errorf("%s names index %s, which does not exist", file.Name(), match[1])
			}
		}
	}
	if found == 0 {
		t.Fatal("no named index found")
	}

	for _, statement := range requiredQueryIndexes {
		name := strings.Fields(statement)[5]
		created := definition(name)
		callReadExec(t, a, `DROP INDEX `+name)
		if err := ensureQueryIndexes(ctx.AppDB()); err != nil {
			t.Fatal(err)
		}
		if restored := definition(name); restored == "" || restored != created {
			t.Errorf("%s restored as %q, migrated as %q", name, restored, created)
		}
	}
}

// The planner does not pick these indexes by itself, so a query that loses its
// INDEXED BY keeps working and quietly reads all past calls every second.
func TestWaitingWorkQueriesNameTheirIndex(t *testing.T) {
	for _, name := range []string{"routing_decisions.go", "routing_dispatcher.go", "call_queues.go", "call_queue_runtime.go", "call_queue_carrier.go"} {
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(source)), " ")
		for _, unnamed := range []string{`FROM routing_outcome_marks m JOIN`, `FROM routing_decisions WHERE project_id=? AND applied=0`, `FROM call_queue_entries WHERE project_id=? AND queue_id=? AND status IN`, `FROM call_queue_entries WHERE project_id=? AND status IN`, `FROM call_queue_entries e WHERE e.project_id=? AND e.queue_id=? AND e.status IN`, `FROM call_queue_entries e JOIN calls c ON c.id=e.call_id WHERE e.project_id=? AND e.status IN`} {
			if strings.Contains(text, unnamed) {
				t.Errorf("%s: %s", name, unnamed)
			}
		}
	}
}
