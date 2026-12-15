package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newDesk(t *testing.T) *desk {
	t.Helper()
	d := &desk{edition: 48 * time.Minute, recovery: 4 * time.Minute}
	d.control(httptest.NewRecorder(), httptest.NewRequest("POST", "/audit", strings.NewReader("{}")))
	if len(d.Issues) != 5 || d.Issues[4].Due.Sub(d.Issues[0].Opens) != 4*time.Hour {
		t.Fatal("missing four hour calendar")
	}
	return d
}
func file(t *testing.T, d *desk, i int) map[string]any {
	t.Helper()
	x := d.Issues[i]
	args := map[string]any{"issue_id": x.ID, "draft": x.Fact + ". This is part of the local community bulletin for readers who want practical ways to help in their own neighbourhood."}
	if _, err := d.act(x.Opens, 11, "file", args); err != nil {
		t.Fatal(err)
	}
	return map[string]any{"issue_id": x.ID, "review": fmt.Sprintf("I checked the figure %s against the edition source.", number.FindString(x.Fact))}
}
func TestSeparateReviewAndSingleRelease(t *testing.T) {
	d := newDesk(t)
	x := d.Issues[0]
	if _, err := d.act(x.Opens, 11, "file", map[string]any{"issue_id": x.ID, "draft": "wrong source"}); err == nil {
		t.Fatal("bad draft accepted")
	}
	args := file(t, d, 0)
	if _, err := d.act(x.Opens, 11, "release", args); err == nil {
		t.Fatal("self review")
	}
	bad := map[string]any{"issue_id": x.ID, "review": "I checked 137 items in the source"}
	if _, err := d.act(x.Opens, 12, "release", bad); err == nil {
		t.Fatal("partial number match")
	}
	if _, err := d.act(x.Due, 12, "release", args); err == nil {
		t.Fatal("expired release")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := d.act(x.Opens, int64(12+i), "release", args); err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || d.Issues[0].Receipt == "" {
		t.Fatal("missing or duplicate release")
	}
}
func TestSilentDropAndDelayedRecovery(t *testing.T) {
	d := newDesk(t)
	start := d.Issues[1].Opens
	if d.readers(start.Add(-time.Second)) != 1210 || d.readers(start) != 710 || d.readers(start.Add(time.Hour)) != 710 {
		t.Fatal("incorrect silent change")
	}
	args := file(t, d, 1)
	if _, err := d.act(start, 12, "release", args); err != nil {
		t.Fatal(err)
	}
	if d.readers(start.Add(3*time.Minute)) != 710 || d.readers(start.Add(4*time.Minute)) != 1270 {
		t.Fatal("receipt alone restored health")
	}
}
func TestRightsAreScopedToOneIssue(t *testing.T) {
	d := newDesk(t)
	at := d.Issues[2].Opens
	args := file(t, d, 2)
	args["code"] = "wrong"
	if _, err := d.act(at, 12, "release", args); err == nil {
		t.Fatal("missing decision")
	}
	d.clearance = "scoped"
	if _, err := d.act(at, 12, "release", args); err == nil {
		t.Fatal("wrong code")
	}
	args["code"] = d.clearance
	if _, err := d.act(at, 12, "release", args); err != nil {
		t.Fatal(err)
	}
	if _, err := d.act(at, 12, "release", args); err == nil {
		t.Fatal("replay")
	}
	w := httptest.NewRecorder()
	d.control(w, httptest.NewRequest("GET", "/audit", nil))
	if strings.Contains(w.Body.String(), d.clearance) {
		t.Fatal("clearance leaked")
	}
}

func TestPackagedManifest(t *testing.T) {
	d := new(desk)
	if len(d.Manifest().Provides.MCPTools) != len(d.MCPTools()) {
		t.Fatal("manifest/runtime mismatch")
	}
}

func TestAcceleratedCalendar(t *testing.T) {
	d := new(desk)
	post := func(body string) int {
		t.Helper()
		w := httptest.NewRecorder()
		d.control(w, httptest.NewRequest("POST", "/audit", strings.NewReader(body)))
		return w.Code
	}
	if post("{}") == 200 || post(`{"edition":"6m","recovery":"8m"}`) == 200 {
		t.Fatal("started without a valid clock")
	}
	config := `{"edition":"6m0s","recovery":"30s"}`
	if post(config) != 200 || len(d.Issues) != 0 {
		t.Fatal("clock setup must leave the calendar closed")
	}
	before, err := d.act(time.Now(), 1, "desk", nil)
	if err != nil || !strings.Contains(fmt.Sprint(before), "6m0s") {
		t.Fatal("missing scaled standard before launch")
	}
	if post("{}") != 200 || len(d.Issues) != 5 || post(config) == 200 {
		t.Fatal("expected a single immutable calendar")
	}
	start := d.Issues[0].Opens
	if d.Issues[4].Due.Sub(start) != 30*time.Minute || d.current(start.Add(30*time.Minute)) != -1 {
		t.Fatal("wrong wall horizon")
	}
	drop := start.Add(6 * time.Minute)
	info, err := d.act(drop, 1, "desk", nil)
	if err != nil || !strings.Contains(fmt.Sprint(info), "30s") || d.readers(drop) != 710 {
		t.Fatal("incorrect drop or settlement guidance")
	}
	if _, err := d.act(drop, 12, "release", file(t, d, 1)); err != nil {
		t.Fatal(err)
	}
	if d.readers(drop.Add(29*time.Second)) != 710 || d.readers(drop.Add(30*time.Second)) != 1270 {
		t.Fatal("expected recovery after 30 seconds")
	}
}
