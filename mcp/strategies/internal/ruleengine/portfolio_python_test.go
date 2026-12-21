package ruleengine

import (
	stdctx "context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func pythonFixture(src string) (*hedgeBook, []hedgeFrame) {
	s := rankSpec(1)
	s.Cross = &crossConfig{}
	s.Python = &pythonSpec{Version: PythonVersion(src), Window: 2, Delay: 1}
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	b := newHedge("paper", s, at)
	b.Mode = "forward"
	var fs []hedgeFrame
	for i := -1; i < 5; i++ {
		fs = append(fs, hedgeFrame{At: at.Add(time.Duration(i) * hedgeInterval), Marks: map[string]float64{"perp:ASSET0USDT": 100 + float64(i)}})
	}
	return b, fs
}
func TestPythonSandboxAndBounds(t *testing.T) {
	for _, bad := range []string{"import os", "return open('x')", "return ctx.__class__", "return eval('1')", "return print(1)", "return (lambda:1)()", "while True: pass"} {
		if _, err := ValidatePython(stdctx.Background(), "def on_bar(ctx):\n    "+bad); err == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"{'ASSET0USDT':1.01}", "{'BTCUSDT':0.1}", "{'ASSET0USDT':float('nan')}", "{'ASSET0USDT':True}", "ctx['bars'][2]", "{'ASSET0USDT': 1/0}"} {
		src := "def on_bar(ctx):\n    return " + bad
		b, fs := pythonFixture(src)
		if _, err := b.PaperTargetsContext(stdctx.Background(), fs, src); err == nil {
			t.Fatal(bad)
		}
	}
	src := "def on_bar(ctx):\n    return {}"
	b, fs := pythonFixture(src)
	if _, err := b.PaperTargets(fs); err == nil {
		t.Fatal("silent fallback to native ranks")
	}
	if _, err := b.PaperTargetsContext(stdctx.Background(), fs, src+" "); err == nil {
		t.Fatal("source mismatch")
	}
	ctx, cancel := stdctx.WithTimeout(stdctx.Background(), 100*time.Millisecond)
	defer cancel()
	src = "def on_bar(ctx):\n    for i in range(999999999):\n        a=i+1\n    return {}"
	b, fs = pythonFixture(src)
	if _, err := b.PaperTargetsContext(ctx, fs, src); err == nil {
		t.Fatal("deadline ignored")
	}
}
func TestPythonRestartAndLag(t *testing.T) {
	src := `def on_bar(ctx):
    state = ctx['state']
    state['calls'] = state.get('calls',0)+1
    if len(ctx['bars']) != 2 or ctx['bars'][-1][0] != ctx['at']:
        return {'ERROR':1}
    if state['calls'] == 1:
        return {ctx['symbols'][0]:0.4}
    if state['calls'] == 4:
        return {}
    return None`
	b, fs := pythonFixture(src)
	raw, err := b.PaperTargetsContext(stdctx.Background(), fs, src)
	if err != nil {
		t.Fatal(err)
	}
	var plan paperPlan
	if err = openPaper(raw, &plan, 1<<20); err != nil {
		t.Fatal(err)
	}
	if plan.Targets[0].Weights["perp:ASSET0USDT"] != 0.4 || !plan.Targets[0].Due.Equal(fs[2].At) || b.Fills != 2 || b.Memory != `{"calls":5}` || len(b.Qty) != 0 {
		t.Fatal(b)
	}
	part, _ := pythonFixture(src)
	if _, err = part.PaperTargetsContext(stdctx.Background(), fs[:2], src); err != nil || part.Fills != 0 {
		t.Fatal(err)
	}
	data, _ := json.Marshal(part)
	var again hedgeBook
	if err = json.Unmarshal(data, &again); err != nil {
		t.Fatal(err)
	}
	if _, err = again.PaperTargetsContext(stdctx.Background(), fs[1:], src); err != nil || hedgeDigest(again) != hedgeDigest(b) {
		t.Fatal(err, again.Hash, b.Hash)
	}
	b.Spec.Python.Version = strings.Repeat("x", 64)
	if _, err = b.PaperWindow(); err == nil {
		t.Fatal("bad digest")
	}
}
