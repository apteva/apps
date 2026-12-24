package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/cdputil"
	"github.com/apteva/apps/mcp/computer/internal/browser/som"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// fixture serves html at / and extra pages at their paths, and opens / in a
// 1200x700 local session.
func fixture(t *testing.T, html string, extra map[string]string) (*Computer, string) {
	t.Helper()
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" {
		t.Skip("set RUN_COMPUTER_APP_BROWSER_TESTS=1")
	}
	t.Setenv("APTEVA_HEADLESS_BROWSER", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		body, ok := extra[r.URL.Path]
		if !ok {
			body = html
		}
		fmt.Fprint(w, "<!doctype html>"+body)
	}))
	t.Cleanup(server.Close)
	c, err := New(computer.DisplaySize{Width: 1200, Height: 700})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.OpenSession(computer.OpenOptions{URL: server.URL}); err != nil {
		t.Fatal(err)
	}
	return c, server.URL
}

func eval[T any](t *testing.T, c *Computer, script string) T {
	t.Helper()
	var out T
	if err := cdputil.Run(c.ctx, chromedp.Evaluate(script, &out)); err != nil {
		t.Fatalf("evaluate %s: %v", script, err)
	}
	return out
}

func refresh(t *testing.T, c *Computer) []computer.SetOfMarkTarget {
	t.Helper()
	if err := c.RefreshSemantics(); err != nil {
		t.Fatal(err)
	}
	return c.LastSetOfMark()
}

func names(marks []computer.SetOfMarkTarget) map[string]computer.SetOfMarkTarget {
	out := map[string]computer.SetOfMarkTarget{}
	for _, m := range marks {
		out[m.AccessibleName] = m
	}
	return out
}

func clickMark(c *Computer, m computer.SetOfMarkTarget) error {
	return c.ExecuteAction(computer.Action{Type: "click", Label: m.Label, TargetID: m.ID, EnforceConsequence: true})
}

func press(t *testing.T, c *Computer, key string) {
	t.Helper()
	if err := c.ExecuteAction(computer.Action{Type: "key", Key: key}); err != nil {
		t.Fatalf("key %s: %v", key, err)
	}
}

func otherTab(t *testing.T, c *Computer) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		infos, err := chromedp.Targets(c.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, info := range infos {
			if info.Type == "page" && string(info.TargetID) != c.ActiveTabID() {
				return string(info.TargetID)
			}
		}
	}
	t.Fatal("no second tab opened")
	return ""
}

func TestRegressionRepeatedKeysGetDistinctStableTargetIDs(t *testing.T) {
	c, _ := fixture(t, `<body><script>log=[]</script>
<div id=rows><p class=row>A <button data-testid=archive onclick="log.push('A')">Archive</button></p><p class=row>B <button data-testid=archive onclick="log.push('B')">Archive</button></p><p class=row>C <button data-testid=archive onclick="log.push('C')">Archive</button></p></div>
<p><label><input type=checkbox name="ids[]" value=1>one</label><br><label><input type=checkbox name="ids[]" value=2>two</label></p>
<button id=only onclick="log.push('only')">Only</button>
<x-card></x-card><x-card></x-card>
<script>customElements.define('x-card',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<button id=ok>Card</button>';this.shadowRoot.querySelector('button').onclick=()=>log.push('card'+[...document.querySelectorAll('x-card')].indexOf(this))}})</script>`, nil)
	marks := refresh(t, c)
	seen := map[string]bool{}
	var archive, cards []computer.SetOfMarkTarget
	for _, m := range marks {
		if seen[m.ID] {
			t.Errorf("target id %s is used twice", m.ID)
		}
		seen[m.ID] = true
		switch m.AccessibleName {
		case "Archive":
			archive = append(archive, m)
		case "Card":
			cards = append(cards, m)
		}
	}
	if len(archive) != 3 || len(cards) != 2 {
		t.Fatalf("marks: %+v", marks)
	}
	for _, m := range append(archive[:2:2], cards[0]) {
		if err := clickMark(c, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.ExecuteAction(computer.Action{Type: "set_checked", TargetID: names(marks)["one"].ID, Label: names(marks)["one"].Label, Checked: true}); err != nil {
		t.Fatal(err)
	}
	if got := eval[[]string](t, c, `log`); !reflect.DeepEqual(got, []string{"A", "B", "card0"}) {
		t.Errorf("clicked %v", got)
	}
	if got := eval[[]bool](t, c, `[...document.querySelectorAll('input')].map(e=>e.checked)`); !reflect.DeepEqual(got, []bool{true, false}) {
		t.Errorf("checked %v", got)
	}

	// A re-rendered node keeps its id; removing a row never moves its id on.
	eval[any](t, c, `(()=>{const b=document.getElementById('only');b.replaceWith(b.cloneNode(true));document.querySelectorAll('.row')[0].remove();return null})()`)
	after := map[string]bool{}
	for _, m := range refresh(t, c) {
		after[m.ID] = true
	}
	if !after[names(marks)["Only"].ID] {
		t.Error("a unique key lost its id when its node was replaced")
	}
	if after[archive[0].ID] || !after[archive[1].ID] || !after[archive[2].ID] {
		t.Error("removing row A changed which rows hold the ids of B and C")
	}
	if err := clickMark(c, archive[0]); err == nil || !computer.InputNotDispatched(err) {
		t.Errorf("click on the removed row: %v", err)
	}
}

func TestRegressionDialogsAreAnsweredAndReported(t *testing.T) {
	c, base := fixture(t, `<button id=a onclick="alert('hello');out='alerted'">Alert</button><button id=c onclick="out=confirm('Remove it?')">Confirm</button><button id=p onclick="out=prompt('Name?','x')">Prompt</button><button id=late onclick="setTimeout(()=>out=confirm('Late?'),300)">Late</button><input id=i onkeydown="out=confirm('Key?')"><script>out='none'</script>`,
		map[string]string{"/popup": `<button id=x onclick="out=confirm('In popup?')">Ask</button><script>out='none'</script>`, "/leave": `<input id=i><script>onbeforeunload=e=>{e.preventDefault();e.returnValue='x'}</script>`})
	run := func(a computer.Action, want any, answer computer.Dialog) {
		t.Helper()
		started := time.Now()
		if err := c.ExecuteAction(a); err != nil {
			t.Fatalf("%+v: %v", a, err)
		}
		if took := time.Since(started); took > 15*time.Second {
			t.Errorf("blocked for %v", took)
		}
		if got := eval[any](t, c, `out`); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: page got %v, want %v", answer.Message, got, want)
		}
		got := c.TakeDialogs()
		if len(got) != 1 || got[0].TabID == "" {
			t.Fatalf("dialogs: %+v", got)
		}
		got[0].TabID = ""
		if got[0] != answer {
			t.Errorf("reported %+v, want %+v", got[0], answer)
		}
	}
	run(computer.Action{Type: "click", Selector: "#a"}, "alerted", computer.Dialog{Type: "alert", Message: "hello", Answer: "accepted"})
	run(computer.Action{Type: "click", Selector: "#c"}, false, computer.Dialog{Type: "confirm", Message: "Remove it?", Answer: "dismissed"})
	run(computer.Action{Type: "click", Selector: "#c", Dialog: "accept"}, true, computer.Dialog{Type: "confirm", Message: "Remove it?", Answer: "accepted", Requested: true})
	run(computer.Action{Type: "click", Selector: "#c"}, false, computer.Dialog{Type: "confirm", Message: "Remove it?", Answer: "dismissed"})
	run(computer.Action{Type: "click", Selector: "#p", Dialog: "accept", DialogText: "Ada"}, "Ada", computer.Dialog{Type: "prompt", Message: "Name?", Answer: "accepted", Text: "Ada", Requested: true})
	eval[any](t, c, `document.getElementById('i').focus()`)
	run(computer.Action{Type: "key", Key: "a", Dialog: "accept"}, true, computer.Dialog{Type: "confirm", Message: "Key?", Answer: "accepted", Requested: true})
	if err := c.ExecuteAction(computer.Action{Type: "click", Selector: "#late", Dialog: "accept"}); err != nil {
		t.Fatal(err)
	}
	run(computer.Action{Type: "wait", Duration: 800}, true, computer.Dialog{Type: "confirm", Message: "Late?", Answer: "accepted", Requested: true})

	eval[any](t, c, `(()=>{window.open('/popup');return null})()`)
	if err := c.SwitchTab(otherTab(t, c)); err != nil {
		t.Fatal(err)
	}
	if err := cdputil.Run(c.ctx, chromedp.WaitReady("#x")); err != nil {
		t.Fatal(err)
	}
	run(computer.Action{Type: "click", Selector: "#x"}, false, computer.Dialog{Type: "confirm", Message: "In popup?", Answer: "dismissed"})

	if err := c.ExecuteAction(computer.Action{Type: "navigate", URL: base + "/leave"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ExecuteAction(computer.Action{Type: "click", Selector: "#i"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ExecuteAction(computer.Action{Type: "navigate", URL: base + "/popup"}); err != nil {
		t.Fatal(err)
	}
	if got := c.TakeDialogs(); len(got) != 1 || got[0].Type != "beforeunload" || got[0].Answer != "accepted" {
		t.Errorf("leaving a page with unsaved changes: %+v", got)
	}
}

func TestRegressionSavedContextKeepsCookiesAfterTabSwitch(t *testing.T) {
	if os.Getenv("RUN_COMPUTER_APP_BROWSER_TESTS") == "" {
		t.Skip("set RUN_COMPUTER_APP_BROWSER_TESTS=1")
	}
	t.Setenv("APTEVA_HEADLESS_BROWSER", "1")
	t.Setenv("APTEVA_LOCAL_CONTEXT_DIR", t.TempDir())
	launch := func() *Computer {
		c, err := New(computer.DisplaySize{Width: 800, Height: 600})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if err := c.OpenSession(computer.OpenOptions{ContextID: "ctx", Persist: true}); err != nil {
			t.Fatal(err)
		}
		return c
	}
	cookies := func(c *Computer) (n int) {
		t.Helper()
		if err := cdputil.Run(c.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			found, err := network.GetCookies().WithURLs([]string{"https://example.com/"}).Do(ctx)
			n = len(found)
			return err
		})); err != nil {
			t.Fatal(err)
		}
		return n
	}
	c := launch()
	eval[any](t, c, `(()=>{window.open('about:blank#x');return null})()`)
	if err := c.SwitchTab(otherTab(t, c)); err != nil {
		t.Fatal(err)
	}
	set := func(name string) {
		t.Helper()
		expires := cdp.TimeSinceEpoch(time.Now().Add(100 * time.Hour))
		if err := cdputil.Run(c.ctx, network.SetCookie(name, "secret").WithURL("https://example.com/").WithExpires(&expires)); err != nil {
			t.Fatal(err)
		}
	}
	set("closed")
	_ = c.Close()
	c = launch()
	if n := cookies(c); n != 1 {
		t.Fatalf("%d cookies survived Close, want 1", n)
	}
	// Relaunching for another profile uses the same teardown.
	eval[any](t, c, `(()=>{window.open('about:blank#x');return null})()`)
	if err := c.SwitchTab(otherTab(t, c)); err != nil {
		t.Fatal(err)
	}
	set("relaunched")
	for _, id := range []string{"other", "ctx"} {
		if err := c.OpenSession(computer.OpenOptions{ContextID: id, Persist: true}); err != nil {
			t.Fatal(err)
		}
	}
	if n := cookies(c); n != 2 {
		t.Fatalf("%d cookies survived a relaunch, want 2", n)
	}
}

func TestRegressionEphemeralCloseDoesNotWaitForAFlush(t *testing.T) {
	c, _ := fixture(t, `<p>x`, nil)
	started := time.Now()
	_ = c.Close()
	if took := time.Since(started); took > 2*time.Second {
		t.Errorf("close took %v", took)
	}
}

func TestRegressionKeysReachThePage(t *testing.T) {
	c, _ := fixture(t, `<script>log=[]</script><form onsubmit="log.push('submit');return false"><input id=q><button>go</button></form><button id=b onclick="log.push('pressed')">B</button><textarea id=ta></textarea>`, nil)
	eval[any](t, c, `document.getElementById('q').focus()`)
	press(t, c, "Enter")
	eval[any](t, c, `document.getElementById('b').focus()`)
	press(t, c, "Enter")
	press(t, c, "Space")
	if got := eval[[]string](t, c, `log`); !reflect.DeepEqual(got, []string{"submit", "pressed", "pressed"}) {
		t.Errorf("events %v", got)
	}
	eval[any](t, c, `document.getElementById('ta').focus()`)
	for _, key := range []string{"a", "Enter", "Space", "shift+b", "shift+1", "ctrl+x", "c"} {
		press(t, c, key)
	}
	if got := eval[string](t, c, `document.getElementById('ta').value`); got != "a\n B!c" {
		t.Errorf("textarea %q", got)
	}
}

func TestRegressionLabelClickHitsOnlyItsTarget(t *testing.T) {
	c, _ := fixture(t, `<body style="margin:0"><script>log=[]</script>
<button id=big style="position:absolute;top:300px;left:0;width:300px;height:1500px" onclick="log.push('big')">Big</button>
<button id=save style="position:absolute;top:10px;left:600px" onclick="log.push('save')"><span><b>Save</b></span></button>
<label style="position:absolute;top:60px;left:600px;width:300px"><input id=box type=checkbox style="opacity:0.2" onchange="log.push('box')"><span style="position:absolute;inset:0">Subscribe</span></label>
<x-a style="position:absolute;top:120px;left:600px"></x-a>
<iframe style="position:absolute;top:180px;left:600px;border:7px solid" srcdoc="<body style='margin:0'><button onclick=&quot;parent.log.push('frame')&quot;>Framed</button>"></iframe>
<p style="position:absolute;top:400px;left:600px;width:190px;font:16px monospace">aaaaaaaaaaaaa <a id=wrap href="#x" onclick="log.push('link')">bbb cccccccccccccccc</a> dddddddddd</p>
<script>customElements.define('x-a',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<button>Shadowed</button>';this.shadowRoot.querySelector('button').onclick=()=>log.push('shadow')}})</script>`, nil)
	if err := cdputil.Run(c.ctx, chromedp.Poll(`document.querySelector('iframe').contentDocument.querySelector('button')!==null`, nil)); err != nil {
		t.Fatal(err)
	}
	marks := names(refresh(t, c))
	want := []string{}
	for _, step := range [][2]string{{"Big", "big"}, {"Save", "save"}, {"Subscribe", "box"}, {"Shadowed", "shadow"}, {"Framed", "frame"}, {"bbb cccccccccccccccc", "link"}} {
		m, ok := marks[step[0]]
		if !ok {
			t.Fatalf("%s has no label: %+v", step[0], marks)
		}
		if err := clickMark(c, m); err != nil {
			t.Errorf("%s: %v", step[0], err)
		}
		want = append(want, step[1])
		if got := eval[[]string](t, c, `log`); !reflect.DeepEqual(got, want) {
			t.Fatalf("after %s: %v, want %v", step[0], got, want)
		}
	}

	// Scrolled out of view since the screenshot: brought back, then clicked.
	eval[any](t, c, `(()=>{log.length=0;scrollTo(0,900);return null})()`)
	if err := clickMark(c, marks["Save"]); err != nil {
		t.Errorf("off-screen target: %v", err)
	}
	if got := eval[[]string](t, c, `log`); !reflect.DeepEqual(got, []string{"save"}) {
		t.Errorf("off-screen target: %v", got)
	}

	// Covered since the screenshot: refused, and the cover is named.
	eval[any](t, c, `(()=>{log.length=0;const d=document.createElement('div');d.id='consent';d.setAttribute('role','dialog');d.style='position:fixed;inset:0;background:#fff;z-index:9';d.textContent='We use cookies';d.onclick=()=>log.push('cover');document.body.append(d);return null})()`)
	for _, name := range []string{"Save", "Framed", "Shadowed"} {
		err := clickMark(c, marks[name])
		if err == nil || !computer.InputNotDispatched(err) || !strings.Contains(err.Error(), "<div#consent role=dialog>") || !strings.Contains(err.Error(), "We use cookies") {
			t.Errorf("covered %s: %v", name, err)
		}
	}
	if got := eval[[]string](t, c, `log`); len(got) != 0 {
		t.Errorf("the covering element received the click: %v", got)
	}
}

func TestRegressionClickKeepsFocusThePageMoved(t *testing.T) {
	c, _ := fixture(t, `<script>log=[]</script><button id=open onclick="f.hidden=false;f.focus()">Search</button><input id=f hidden onblur="log.push('blur');this.hidden=true"><input id=plain>`, nil)
	if err := c.ExecuteAction(computer.Action{Type: "click", Selector: "#open"}); err != nil {
		t.Fatal(err)
	}
	if got := eval[string](t, c, `document.activeElement.id+':'+log.join()`); got != "f:" {
		t.Errorf("the click closed the search box it opened: %q", got)
	}
	if err := c.ExecuteAction(computer.Action{Type: "click", Selector: "#plain"}); err != nil {
		t.Fatal(err)
	}
	if got := eval[string](t, c, `document.activeElement.id`); got != "plain" {
		t.Errorf("clicked field is not focused: %q", got)
	}
}

func TestRegressionSelfClosedTabFallsBackToItsOpener(t *testing.T) {
	c, _ := fixture(t, `<p>opener</p>`, map[string]string{"/popup": `<button id=done onclick="window.close()">Done</button>`, "/late": `<p>popup</p><script>setTimeout(()=>window.close(),1500)</script>`})
	opener := c.ActiveTabID()
	for _, path := range []string{"/popup", "/late"} {
		eval[any](t, c, fmt.Sprintf(`(()=>{window.open('%s');return null})()`, path))
		popup := otherTab(t, c)
		if err := c.SwitchTab(popup); err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		if path == "/popup" {
			if err := cdputil.Run(c.ctx, chromedp.WaitReady("#done")); err != nil {
				t.Fatal(err)
			}
			result := &computer.ClickResult{}
			if err := c.ExecuteAction(computer.Action{Type: "click", Selector: "#done", ClickResult: result}); err != nil || !result.ActionDispatched {
				t.Errorf("click that closed its window: %v %+v", err, result)
			}
		} else {
			time.Sleep(2500 * time.Millisecond)
		}
		if _, err := c.Screenshot(); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if took := time.Since(started); took > 15*time.Second {
			t.Errorf("%s: recovery took %v", path, took)
		}
		tabs, err := c.ListTabs()
		if err != nil || len(tabs) != 1 || tabs[0].ID != opener || !tabs[0].Active {
			t.Fatalf("%s: tabs %+v %v", path, tabs, err)
		}
	}
	if got := eval[string](t, c, `document.body.innerText`); got != "opener" {
		t.Errorf("continued in %q", got)
	}
}

func TestRegressionClosedOriginalTabKeepsBrowserUsable(t *testing.T) {
	c, _ := fixture(t, `<p>first</p>`, map[string]string{"/popup": `<p>second</p>`})
	eval[any](t, c, `(()=>{window.name='first';window.open('/popup');return null})()`)
	second := otherTab(t, c)
	first := c.ActiveTabID()
	if err := c.SwitchTab(second); err != nil {
		t.Fatal(err)
	}
	if err := c.SwitchTab(first); err != nil {
		t.Fatal(err)
	}
	// Close the active, original tab from outside the session's own control.
	if err := cdputil.Run(c.ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Browser.Execute(ctx, "Target.closeTarget", json.RawMessage(`{"targetId":"`+first+`"}`), nil)
	})); err != nil {
		t.Logf("close: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := c.Screenshot(); err != nil {
		t.Fatal(err)
	}
	if c.ActiveTabID() != second || eval[string](t, c, `document.body.innerText`) != "second" {
		t.Fatalf("active tab %s", c.ActiveTabID())
	}
}

func TestRegressionFollowedPopupGetsLaunchSettings(t *testing.T) {
	c, _ := fixture(t, `<p>x`, map[string]string{"/popup": `<script>seen=[navigator.userAgent.includes('Headless'),navigator.webdriver===undefined,navigator.plugins.length]</script>`})
	eval[any](t, c, `(()=>{window.open('/popup','_blank','width=500,height=400');return null})()`)
	if err := c.SwitchTab(otherTab(t, c)); err != nil {
		t.Fatal(err)
	}
	const probe = `[innerWidth,innerHeight,navigator.userAgent.includes('Headless')?1:0,navigator.webdriver===undefined?1:0,navigator.plugins.length]`
	want := []int{1200, 700, 0, 1, 3}
	if got := eval[[]int](t, c, probe); !reflect.DeepEqual(got, want) {
		t.Errorf("popup as opened: %v, want %v", got, want)
	}
	if err := c.ExecuteAction(computer.Action{Type: "reload"}); err != nil {
		t.Fatal(err)
	}
	if got := eval[[]any](t, c, `seen`); !reflect.DeepEqual(got, []any{false, true, float64(3)}) {
		t.Errorf("popup page script saw %v", got)
	}
}

func TestRegressionSelectOptionIgnoresHighlightClass(t *testing.T) {
	c, _ := fixture(t, `<button id=c role=combobox aria-haspopup=listbox aria-controls=lb aria-expanded=false onclick="lb.hidden=false;this.setAttribute('aria-expanded','true')">Pick</button>
<div id=lb role=listbox hidden><div role=option aria-selected=false class="opt active">Red</div><div role=option aria-selected=false class=opt>Blue</div></div>
<script>picked='';document.querySelectorAll('[role=option]').forEach(o=>o.onclick=()=>{picked=o.textContent;document.querySelectorAll('[role=option]').forEach(p=>p.setAttribute('aria-selected',String(p===o)))})</script>`, nil)
	if err := c.ExecuteAction(computer.Action{Type: "select_option", Selector: "#c", Text: "Red"}); err != nil {
		t.Fatal(err)
	}
	if got := eval[string](t, c, `picked`); got != "Red" {
		t.Errorf("reported success but the page has %q", got)
	}
}

func TestRegressionLabelsCoverNestedAndPortalledControls(t *testing.T) {
	c, _ := fixture(t, `<button>Behind</button><ul role=listbox><li role=option>PageList</li></ul>
<div role=dialog aria-modal=true style="position:fixed;left:200px;top:100px;width:500px;height:400px;background:#eee"><button aria-controls=menu>InDialog</button><x-out></x-out><iframe srcdoc="<button>InFrame</button><x-in></x-in><script>customElements.define('x-in',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<button>InFrameShadow</button>'}})</script>"></iframe></div>
<div id=portal style="position:fixed;left:250px;top:380px;z-index:99;background:#fff"><div role=listbox><div role=option>Red</div><div role=option>Blue</div></div></div>
<div role=menu id=menu style="position:fixed;left:900px;top:300px;background:#fff"><div role=menuitem>Owned</div></div>
<script>customElements.define('x-in',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<button>InnerShadow</button>'}});customElements.define('x-out',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<button>OuterShadow</button><x-in></x-in>'}})</script>`, nil)
	if err := cdputil.Run(c.ctx, chromedp.Poll(`!!document.querySelector('iframe').contentDocument.querySelector('x-in')?.shadowRoot`, nil)); err != nil {
		t.Fatal(err)
	}
	got := names(refresh(t, c))
	for _, name := range []string{"InDialog", "OuterShadow", "InnerShadow", "InFrame", "InFrameShadow", "Red", "Blue", "Owned"} {
		if _, ok := got[name]; !ok {
			t.Errorf("%s has no label", name)
		}
	}
	for _, name := range []string{"Behind", "PageList"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s is outside the dialog and must not be labelled", name)
		}
	}
	if err := clickMark(c, got["InFrameShadow"]); err != nil {
		t.Errorf("click in a shadow root inside a frame: %v", err)
	}
}

func TestRegressionSetTextInFramesAndShadowRoots(t *testing.T) {
	c, _ := fixture(t, `<iframe style="width:600px;height:260px" srcdoc="<input id=i aria-label=FrameInput><textarea id=t aria-label=FrameArea></textarea><div id=e aria-label=FrameEditor contenteditable=true style='height:40px'>old</div>"></iframe><x-a></x-a><input id=top aria-label=Top>
<script>customElements.define('x-a',class extends HTMLElement{connectedCallback(){this.attachShadow({mode:'open'}).innerHTML='<input aria-label=ShadowInput><div aria-label=ShadowEditor contenteditable=true style="height:40px">old</div>'}})</script>`, nil)
	if err := cdputil.Run(c.ctx, chromedp.Poll(`!!document.querySelector('iframe').contentDocument.querySelector('#e')`, nil)); err != nil {
		t.Fatal(err)
	}
	marks := names(refresh(t, c))
	for _, name := range []string{"FrameInput", "FrameArea", "FrameEditor", "ShadowInput", "ShadowEditor", "Top"} {
		m, ok := marks[name]
		if !ok {
			t.Fatalf("%s has no label", name)
		}
		if err := c.ExecuteAction(computer.Action{Type: "set_text", Label: m.Label, TargetID: m.ID, Text: "new " + name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	got := eval[[]string](t, c, `(()=>{const d=document.querySelector('iframe').contentDocument,s=document.querySelector('x-a').shadowRoot;return [d.querySelector('#i').value,d.querySelector('#t').value,d.querySelector('#e').innerText.trim(),s.querySelector('input').value,s.querySelector('div').innerText.trim(),document.querySelector('#top').value]})()`)
	want := []string{"new FrameInput", "new FrameArea", "new FrameEditor", "new ShadowInput", "new ShadowEditor", "new Top"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fields %q", got)
	}
}

func TestRegressionLoadingIndicatorsAreCountedOncePerDocument(t *testing.T) {
	c, _ := fixture(t, `<body><div role=progressbar style="width:20px;height:20px">.</div><script>for(let i=0;i<150;i++){const b=document.createElement('button');b.textContent='b'+i;document.body.append(b)}
queries=0;const q=Document.prototype.querySelectorAll;Document.prototype.querySelectorAll=function(s){if(s.includes('[aria-busy="true"]'))queries++;return q.call(this,s)}</script>`, nil)
	marks := refresh(t, c)
	if len(marks) == 0 || marks[0].PageLoadingCount != 1 {
		t.Fatalf("page_loading_indicators: %+v", marks)
	}
	// In one evaluation, so the stability tracker's own query is not counted.
	if got := eval[int](t, c, `(()=>{queries=0;`+strings.TrimSpace(som.EnumScript)+`;return queries})()`); got != 1 {
		t.Errorf("%d page-wide loading queries for one screenshot", got)
	}
}
