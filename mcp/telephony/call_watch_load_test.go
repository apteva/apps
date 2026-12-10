package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestCallWatchLoad replays a busy floor: 25 screens watching calls, 20 live
// calls and 10,000 finished ones, at a normal and a very busy rate of call
// changes. It reports cost, so it only runs on request:
//
//	TELEPHONY_CALL_WATCH_LOAD=1 go test -run '^TestCallWatchLoad$' -v .
func TestCallWatchLoad(t *testing.T) {
	if os.Getenv("TELEPHONY_CALL_WATCH_LOAD") == "" {
		t.Skip("load test: set TELEPHONY_CALL_WATCH_LOAD=1")
	}
	for _, view := range []string{"", "live"} {
		name := view
		if name == "" {
			name = "history"
		}
		for _, rate := range []int{2, 10} {
			t.Run(fmt.Sprintf("%s/%d_per_second", name, rate), func(t *testing.T) {
				callWatchLoad(t, view, 25, 20, 10000, time.Second/time.Duration(rate), 18*time.Second)
			})
		}
	}
}

func callWatchLoad(t *testing.T, view string, screens, live, history int, every, length time.Duration) {
	softphoneTestCtx(t)
	a := &App{installID: 42}
	var authRequests, listRequests, listBytes, hints atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authRequests.Add(1)
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer load-test-session-")
		writeJSON(w, map[string]any{"user": map[string]any{"id": user, "organization_id": "org-1", "project_id": "project-a"}})
	}))
	defer provider.Close()
	t.Setenv("APTEVA_GATEWAY_URL", provider.URL)

	// Two supervisors see everything; each adviser sees their own calls.
	policy := phonePolicy{Providers: []phoneAuthProvider{{ID: "login", IssuerApp: "auth", IssuerInstallID: "11", URL: provider.URL, Format: "apteva-auth", Actions: []string{"call.read", "call.answer"}}}}
	var destinations []string
	for i := range screens {
		id := fmt.Sprintf("desk%02d", i)
		if _, e := a.saveRoutingDestination("project-a", id, id, "browser", map[string]any{}, true); e != nil {
			t.Fatal(e)
		}
		destinations = append(destinations, id)
	}
	supervisor := func(i int) bool { return i >= screens-2 }
	for i := range screens {
		grant := phoneGrant{Role: "user", Destinations: destinations[i : i+1]}
		if supervisor(i) {
			grant = phoneGrant{Role: "supervisor", Destinations: destinations}
		}
		policy.Users = append(policy.Users, phoneUser{Identity: phoneTestIdentity(fmt.Sprint("user", i)), Enabled: true, phoneGrant: grant})
	}
	if w := phoneTestRequest(a, nil, "PUT", "/access/policy", policy); w.Code != 200 {
		t.Fatal(w.Body)
	}

	directive := strings.Repeat("Accueillir l'appelant et proposer un rendez-vous. ", 26)
	insert := func(id, status string, adviser int, placed, ended time.Time) {
		end := ""
		if !ended.IsZero() {
			end = ended.UTC().Format(time.RFC3339Nano)
		}
		callReadExec(t, a, `INSERT INTO calls(id,thread_id,direction,carrier_slug,status,project_id,peer_kind,peer_token,callback_secret,to_number,from_number,routing_destination_id,directive,voice,audio_bridge_url,placed_at,ended_at,updated_at)
			VALUES(?,?,'inbound','twilio',?,'project-a','human','','','+13502231050','+13334445555',?,?,'','',?,?,?)`, id, "t-"+id, status, destinations[adviser], directive, placed.UTC().Format(time.RFC3339Nano), end, placed.UTC().Format(time.RFC3339Nano))
	}
	own := func(id string, adviser int) {
		callReadExec(t, a, `INSERT INTO telephony_call_owners VALUES(?,'project-a',?,?)`, id, phoneTestIdentity(fmt.Sprint("user", adviser)).key(), destinations[adviser])
	}
	now := time.Now()
	callReadExec(t, a, `BEGIN`)
	for i := range history {
		placed := now.Add(-time.Hour - time.Duration(history-i)*time.Minute)
		insert(fmt.Sprintf("old-%05d", i), "completed", i%screens, placed, placed.Add(3*time.Minute))
		own(fmt.Sprintf("old-%05d", i), i%screens)
	}
	for i := range live {
		insert(fmt.Sprintf("live-%02d", i), "in-progress", i%screens, now.Add(-time.Duration(i)*time.Minute), time.Time{})
		own(fmt.Sprintf("live-%02d", i), i%screens)
	}
	callReadExec(t, a, `COMMIT`)

	mux := http.NewServeMux()
	for _, route := range a.HTTPRoutes() {
		mux.HandleFunc(route.Pattern, route.Handler)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := func(user int, path string) (*http.Response, error) {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		r, _ := http.NewRequestWithContext(ctx, "GET", server.URL+path+separator+"auth_provider=login", nil)
		r.Header.Set("X-Apteva-Project-ID", "project-a")
		r.Header.Set("Authorization", fmt.Sprintf("Bearer load-test-session-user%d", user))
		return http.DefaultClient.Do(r)
	}
	query := ""
	if view != "" {
		query = "?view=" + view
	}
	var mu sync.Mutex
	offered := map[string]time.Time{}
	var latencies []time.Duration
	var ready sync.WaitGroup
	var measuring atomic.Bool
	for user := range screens {
		ready.Add(1)
		go func() {
			res, err := request(user, "/user/calls/events"+query)
			if err != nil || res.StatusCode != 200 {
				t.Errorf("stream: %v %v", res, err)
				ready.Done()
				return
			}
			defer res.Body.Close()
			wake := make(chan struct{}, 1)
			go func() {
				first := true
				for {
					select {
					case <-ctx.Done():
						return
					case <-wake:
					}
					list, err := request(user, "/user/calls"+query)
					if err != nil {
						continue
					}
					body, _ := io.ReadAll(list.Body)
					list.Body.Close()
					seen := time.Now()
					if measuring.Load() {
						listRequests.Add(1)
						listBytes.Add(int64(len(body)))
					}
					if first {
						first = false
						ready.Done()
					}
					if supervisor(user) {
						continue
					}
					mu.Lock()
					for id, at := range offered {
						if bytes.Contains(body, []byte(`"`+id+`"`)) {
							latencies = append(latencies, seen.Sub(at))
							delete(offered, id)
						}
					}
					mu.Unlock()
				}
			}()
			lines := bufio.NewScanner(res.Body)
			for lines.Scan() {
				if strings.Contains(lines.Text(), "calls.changed") {
					if measuring.Load() {
						hints.Add(1)
					}
					select {
					case wake <- struct{}{}:
					default:
					}
				}
			}
		}()
	}
	ready.Wait()
	if t.Failed() {
		return
	}

	cpu := func() time.Duration {
		var u syscall.Rusage
		_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	authRequests.Store(0)
	measuring.Store(true)
	startCPU, start := cpu(), time.Now()
	offers, missing := 0, 0
	var ringing []string
	tick := time.NewTicker(every)
	defer tick.Stop()
	for step := 0; time.Since(start) < length; step++ {
		<-tick.C
		at := time.Now()
		switch step % 5 {
		case 0: // a call rings one adviser
			adviser := (step / 5) % (screens - 2)
			last := fmt.Sprintf("new-%04d", step)
			ringing = append(ringing, last)
			insert(last, "pending", adviser, at, time.Time{})
			callReadExec(t, a, `INSERT INTO call_ring_runs(id,call_id,project_id,node_id,ring_group_id,strategy,status,started_at,deadline_at) VALUES(?,?,'project-a','team','team','sequential','ringing',?,?)`, "run-"+last, last, ringTime(at), ringTime(at.Add(time.Minute)))
			callReadExec(t, a, `INSERT INTO call_offers(id,call_id,project_id,destination_id,status,offered_at,expires_at,run_id,kind,position,timeout_sec) VALUES(?,?,'project-a',?,'offered',?,?,?,'browser',0,20)`, "offer-"+last, last, destinations[adviser], ringTime(at), ringTime(at.Add(20*time.Second)), "run-"+last)
			mu.Lock()
			offered[last] = at
			mu.Unlock()
			offers++
		case 1, 2: // a live call's audio reconnects
			callReadExec(t, a, `UPDATE calls SET media_status=CASE media_status WHEN 'connected' THEN 'reconnecting' ELSE 'connected' END WHERE id=?`, fmt.Sprintf("live-%02d", step%live))
		case 3: // the oldest of three ringing calls ends
			if len(ringing) < 3 {
				break
			}
			last := ringing[0]
			ringing = ringing[1:]
			callReadExec(t, a, `UPDATE call_offers SET status='canceled' WHERE call_id=?`, last)
			callReadExec(t, a, `UPDATE call_ring_runs SET status='canceled' WHERE call_id=?`, last)
			callReadExec(t, a, `UPDATE calls SET status='no-answer',ended_at=? WHERE id=?`, at.UTC().Format(time.RFC3339Nano), last)
		case 4: // an old call's recording arrives
			callReadExec(t, a, `INSERT INTO recordings(id,call_id,project_id,provider,carrier_connection_id,provider_recording_id,storage_status,created_at) VALUES(?,?,'project-a','twilio',1,?,'stored','now')`, fmt.Sprint("rec", step), fmt.Sprintf("old-%05d", step), fmt.Sprint("rec", step))
		}
		a.callChanges.notify("project-a")
	}
	elapsed, used := time.Since(start), cpu()-startCPU
	time.Sleep(time.Second)
	mu.Lock()
	missing = len(offered)
	mu.Unlock()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	if len(latencies) == 0 {
		t.Fatal("no offer reached a screen")
	}
	report, _ := json.Marshal(map[string]any{
		"cpu_core_percent":  int(100 * used / elapsed),
		"list_requests":     listRequests.Load(),
		"list_megabytes":    float64(listBytes.Load()*10/(1<<20)) / 10,
		"bytes_per_request": listBytes.Load() / max(1, listRequests.Load()),
		"hints":             hints.Load(),
		"auth_requests":     authRequests.Load(),
		"offers":            offers,
		"offers_missed":     missing,
		"offer_p50_ms":      latencies[len(latencies)/2].Milliseconds(),
		"offer_p95_ms":      latencies[len(latencies)*95/100].Milliseconds(),
		"offer_max_ms":      latencies[len(latencies)-1].Milliseconds(),
	})
	t.Logf("%s", report)
}
