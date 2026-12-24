package engine

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const ddlCrashRecords = 150000

func ddlCrashIndex() *Index {
	return &Index{Name: "by_v", Unique: true, Fields: []Order{{Field: "v", Direction: "asc"}}}
}

// TestDDLCrashChild is the process TestCrashDuringFailingIndexBuild kills. It
// reports when the build's durable intent is written.
func TestDDLCrashChild(t *testing.T) {
	root := os.Getenv("DATABASE_DDL_CRASH_ROOT")
	if root == "" {
		t.Skip("runs only as a child process")
	}
	m, e := Open(root)
	checkErr(t, e)
	d, e := m.resolve(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	db := d.backend.(*aptevaBackend).db
	go func() {
		for {
			if _, found, e := db.Find([]byte(nativeIntentKey), nil); e == nil && found {
				fmt.Println("intent written")
				return
			}
		}
	}()
	_, e = m.Execute(context.Background(), "p", "index_create", Request{Database: "d", Collection: "c", Index: ddlCrashIndex()})
	fmt.Println("build returned", e)
	time.Sleep(time.Minute)
}

func requireSchemaRecovered(t *testing.T, root string, records string) {
	t.Helper()
	for range 2 {
		m, e := Open(root)
		checkErr(t, e)
		if v := call(t, m, "p", "count", Request{Database: "d", Collection: "c"}).(map[string]any); v["count"] != records {
			t.Fatal(v)
		}
		c := call(t, m, "p", "collection_describe", Request{Database: "d", Collection: "c"}).(Collection)
		if len(c.Indexes) != 1 || c.Indexes[0].Name != "kept" {
			t.Fatalf("indexes after recovery: %v", c.Indexes)
		}
		d, e := m.resolve(context.Background(), "p", "d", "", false)
		checkErr(t, e)
		b := d.backend.(*aptevaBackend)
		if _, found, e := b.db.Find([]byte(nativeIntentKey), nil); e != nil || found {
			t.Fatalf("intent left behind: %v %v", found, e)
		}
		h, e := b.handle(c)
		checkErr(t, e)
		if got := h.ListIndexes(); len(got) != 2 {
			t.Fatalf("native indexes: %v", got)
		}
		_, e = m.Execute(context.Background(), "p", "index_create", Request{Database: "d", Collection: "c", Index: ddlCrashIndex()})
		expectCode(t, e, "unique_conflict")
		checkErr(t, m.Close())
	}
}

func ddlRecoveryFixture(t *testing.T, records int) string {
	t.Helper()
	root := t.TempDir()
	m, e := Open(root)
	checkErr(t, e)
	call(t, m, "p", "database_create", Request{Database: "d", Adapter: "aptevadb"})
	call(t, m, "p", "collection_create", Request{Database: "d", Collection: "c", Fields: []Field{{"id", "text", false}, {"v", "text", true}}})
	call(t, m, "p", "index_create", Request{Database: "d", Collection: "c", Index: &Index{Name: "kept", Fields: []Order{{Field: "v"}}}})
	for i := 0; i < records; i += 1000 {
		rs := make([]Record, 0, 1000)
		for j := i; j < min(i+1000, records); j++ {
			// Only the last two records collide, so the build runs to the end.
			rs = append(rs, Record{"id": fmt.Sprintf("%08d", j), "v": fmt.Sprintf("v%08d", min(j, records-2))})
		}
		call(t, m, "p", "insert", Request{Database: "d", Collection: "c", Records: rs})
	}
	checkErr(t, m.Close())
	return root
}

func TestInterruptedFailingIndexBuildRollsBack(t *testing.T) {
	root := ddlRecoveryFixture(t, 2)
	m, e := Open(root)
	checkErr(t, e)
	before := call(t, m, "p", "collection_describe", Request{Database: "d", Collection: "c"}).(Collection)
	after := cloneCollection(before)
	after.Indexes = append(after.Indexes, *ddlCrashIndex())
	after.Version++
	d, e := m.resolve(context.Background(), "p", "d", "", false)
	checkErr(t, e)
	checkErr(t, d.backend.(*aptevaBackend).db.Upsert([]byte(nativeIntentKey), marshal(nativeDDL{&before, &after})))
	checkErr(t, m.Close())
	requireSchemaRecovered(t, root, "2")
}

func TestCrashDuringFailingIndexBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("loads a large collection")
	}
	root := ddlRecoveryFixture(t, ddlCrashRecords)
	child := exec.Command(os.Args[0], "-test.run=^TestDDLCrashChild$")
	child.Env = append(os.Environ(), "DATABASE_DDL_CRASH_ROOT="+root)
	out, e := child.StdoutPipe()
	checkErr(t, e)
	checkErr(t, child.Start())
	defer child.Process.Kill()
	lines := bufio.NewScanner(out)
	for lines.Scan() && !strings.Contains(lines.Text(), "intent written") {
		if strings.Contains(lines.Text(), "build returned") {
			t.Fatal("the build ended before its intent was seen")
		}
	}
	checkErr(t, child.Process.Kill())
	for lines.Scan() {
		if strings.Contains(lines.Text(), "build returned") {
			t.Skip("the build ended before the kill")
		}
	}
	_ = child.Wait()
	requireSchemaRecovered(t, root, fmt.Sprint(ddlCrashRecords))
}
