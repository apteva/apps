package mobile

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// NativeOptions carries the Android selection guards and list-scroll
// settings. The zero value preserves the original NativeGuarded behaviour.
type NativeOptions struct {
	// Checked maps a selector to the checked state it must have before any
	// action. Supports row-scoped selectors ("Row text >> RadioButton").
	Checked map[string]bool
	// State is native_select's desired end state (default true).
	State *bool
	// Container names the one scrollable list native_scroll_to swipes inside.
	// On native_tap and native_read it scopes the target "ITEM >> PART" to
	// the one entry of that list containing ITEM (see matchAndroidInList).
	Container string
	// Direction is native_scroll_to's direction: "down" (default) or "up".
	Direction string
	// MaxSwipes bounds native_scroll_to (1-20, default 8).
	MaxSwipes int
	// Rows "items" makes native_scroll_to resolve "ITEM >> PART" inside one
	// entry of Container, as native_tap does with a container, instead of
	// inside a clickable row. Empty keeps the clickable-row meaning.
	Rows string
}

func (o NativeOptions) selectionUsed(action string) bool {
	return len(o.Checked) > 0 || action == "native_select" || action == "native_scroll_to" || o.Container != ""
}

// ErrNativeTargetAbsent reports that no visible element matched the target.
// A visible but disabled target is a different error.
var ErrNativeTargetAbsent = errors.New("native target is not visible")

// NativeGuarded returns only a selected field, never the full private UI tree.
func (c *Computer) NativeGuarded(action, app string, required []string, target, text string, values map[string]string, duration int) (string, error) {
	return c.NativeGuardedWithOptions(action, app, required, target, text, values, duration, NativeOptions{})
}

// NativeGuardedWithOptions is NativeGuarded plus Android selection guards
// (native_checked), native_select and native_scroll_to.
func (c *Computer) NativeGuardedWithOptions(action, app string, required []string, target, text string, values map[string]string, duration int, opts NativeOptions) (string, error) {
	if !c.supportsNativeScreen() {
		return "", errors.New("native guards require an Android ADB or native iOS session with UI source")
	}
	if app == "" || len(app) > 255 || len(required) < 1 || len(required) > 12 || len(values) > 12 || len(opts.Checked) > 12 || len(target) > 500 || len(opts.Container) > 500 {
		return "", errors.New("native guards require an app and 1-12 screen markers")
	}
	for _, marker := range required {
		if marker == "" || len(marker) > 500 {
			return "", errors.New("invalid native screen marker")
		}
	}
	if action == "native_wait" {
		if duration < 1 || duration > 28000 || target != "" || text != "" {
			return "", errors.New("native_wait requires a bounded duration and screen markers only")
		}
		timeout := errors.New("native screen wait timed out; no input replayed")
		ctx, cancel := context.WithTimeoutCause(c.ctx(), time.Duration(duration)*time.Millisecond, timeout)
		defer cancel()
		defer c.BindRequest(ctx)()
		for {
			_, err := c.NativeGuardedWithOptions("native_assert", app, required, "", "", values, 0, NativeOptions{Checked: opts.Checked})
			if cause := context.Cause(ctx); cause != nil {
				return "", cause
			}
			if !screenPending(err) {
				return "", err
			}
			timer := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", context.Cause(ctx)
			case <-timer.C:
			}
		}
	}
	if c.lease.Device.Platform == "android" {
		if opts.selectionUsed(action) && !c.supportsSelectionState() {
			return "", errors.New("Android selection guards require Mobile 0.8.0 or later (selection_state)")
		}
		if action == "native_type_secure" {
			if len(opts.Checked) > 0 {
				return "", errors.New("native_checked is not supported with secure input")
			}
			return "", c.androidSecure(app, required, target, text, values)
		}
		return c.androidNative(action, app, required, target, text, values, opts)
	}
	if opts.selectionUsed(action) {
		return "", errors.New("selection guards are Android-only for now")
	}
	if action == "native_read" {
		if target == "" || text != "" {
			return "", errors.New("native_read requires one target and no input text")
		}
		source, err := c.nativeSource()
		if err != nil {
			return "", err
		}
		if err := checkNativeValues(source, app, required, values, ""); err != nil {
			return "", err
		}
		node, err := matchNativeScreen(source, app, required, target, false)
		if err != nil {
			return "", err
		}
		if node.kind == "SecureTextField" || len(node.value) > 4096 {
			return "", errors.New("native field is private or exceeds the read limit")
		}
		return node.value, nil
	}
	return "", c.nativeScreen(action, app, required, target, text, values)
}

type androidNode struct {
	id, kind, value, hint, desc, pkg               string
	x, y, w, h                                     int
	enabled, visible, password, focused, clickable bool
	checkable, checked, selected, scrollable       bool
	multiline                                      bool
	// stateKnown is false when the UI source predates selection state
	// (Mobile < 0.8.0); a missing checked attribute must never read as false.
	stateKnown bool
	parent     int
	// tapX and tapY are the pixel to tap when hasTap is set; see tapPoint.
	tapX, tapY float64
	hasTap     bool
}

// point is where a tap on the node goes: its centre unless pickTarget chose
// another point.
func (n androidNode) point() (float64, float64) {
	if n.hasTap {
		return n.tapX, n.tapY
	}
	return float64(n.x) + float64(n.w)/2, float64(n.y) + float64(n.h)/2
}

func (n androidNode) matches(target string, badged bool) bool {
	if target == "android.widget.EditText[password=true]" {
		return n.password && n.kind == "android.widget.EditText"
	}
	for _, v := range []string{n.id, n.value, n.hint, n.desc} {
		if v == target || (badged && strings.HasPrefix(v, target+", ")) {
			return true
		}
	}
	return false
}

func androidTree(source, app string, width, height int) ([]androidNode, error) {
	d := xml.NewDecoder(strings.NewReader(source))
	nodes := []androidNode{}
	stack := []int{}
	depth, roots := 0, 0
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errors.New("invalid Android UI source")
		}
		switch tag := t.(type) {
		case xml.EndElement:
			if tag.Name.Local == "node" && len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			depth--
		case xml.StartElement:
			depth++
			if depth == 1 {
				roots++
				if tag.Name.Local != "hierarchy" || roots != 1 {
					return nil, errors.New("unexpected Android UI root")
				}
				continue
			}
			if tag.Name.Local != "node" {
				return nil, errors.New("unexpected Android UI element")
			}
			a := map[string]string{}
			for _, v := range tag.Attr {
				a[v.Name.Local] = v.Value
			}
			if depth == 2 && a["package"] != app {
				return nil, fmt.Errorf("%w (Android)", ErrNativeForeground)
			}
			n := androidNode{id: a["resource-id"], kind: a["class"], value: a["text"], desc: a["content-desc"], pkg: a["package"], enabled: a["enabled"] == "true", visible: a["visible-to-user"] != "false", password: a["password"] == "true", focused: a["focused"] == "true", clickable: a["clickable"] == "true", parent: -1}
			// Some editors leave the hint flag set after input. Only hide text
			// that matches a known hint. A false flag protects a literal match.
			showing, known := a["showing-hint-text"]
			hint := a["hint"]
			displayed := showing == "true" && (n.value == "" || n.value == hint)
			legacy := !known && n.value == hint
			if !n.password && androidEditableClass(n.kind) && hint != "" && (displayed || legacy) {
				n.hint = hint
				n.value = ""
			}
			n.multiline = a["multi-line"] == "true"
			_, n.stateKnown = a["checkable"]
			n.checkable, n.checked, n.selected, n.scrollable = a["checkable"] == "true", a["checked"] == "true", a["selected"] == "true", a["scrollable"] == "true"
			x2, y2 := 0, 0
			if count, e := fmt.Sscanf(a["bounds"], "[%d,%d][%d,%d]", &n.x, &n.y, &x2, &y2); e != nil || count != 4 {
				n.visible = false
			}
			n.w, n.h = x2-n.x, y2-n.y
			if depth == 2 && n.visible && n.w > 0 && n.h > 0 && (x2 > width || y2 > height) {
				// The window does not fit the size taken from the last capture,
				// so every bound here would read as off-screen.
				return nil, ErrNativeGeometry
			}
			n.visible = n.visible && n.pkg == app && n.x >= 0 && n.y >= 0 && n.w > 0 && n.h > 0 && x2 <= width && y2 <= height
			if len(stack) > 0 {
				n.parent = stack[len(stack)-1]
				n.visible = n.visible && nodes[n.parent].visible
				// Android's enabled flag belongs to each View. A disabled layout
				// container can contain enabled, actionable account-row buttons.
			}
			nodes = append(nodes, n)
			stack = append(stack, len(nodes)-1)
		}
	}
	if depth != 0 || roots != 1 || len(nodes) == 0 {
		return nil, errors.New("incomplete Android UI source")
	}
	return nodes, nil
}

func matchAndroid(nodes []androidNode, required []string, target string, badged, tap bool, values map[string]string) (androidNode, error) {
	return matchAndroidChecked(nodes, required, target, badged, tap, values, nil)
}

// rowOf returns the nearest clickable ancestor-or-self, the element a tap
// on the node would activate, or -1 when there is none.
func rowOf(nodes []androidNode, i int) int {
	for ; i >= 0; i = nodes[i].parent {
		if nodes[i].clickable {
			return i
		}
	}
	return -1
}

// withinRow reports whether node i is the row itself or inside it.
func withinRow(nodes []androidNode, i, row int) bool {
	for ; i >= 0; i = nodes[i].parent {
		if i == row {
			return true
		}
	}
	return false
}

// matchAndroidChecked resolves markers, value guards, checked guards and the
// target. Selectors may be exact text/id/description, a " > " direct-child
// path, or "ROW >> PART": PART (text/id/description or class) inside the one
// clickable row that ROW belongs to.
func matchAndroidChecked(nodes []androidNode, required []string, target string, badged, tap bool, values map[string]string, checked map[string]bool) (androidNode, error) {
	// A direct-child path scopes repeated form controls to their owning field.
	// Every segment must match exactly; ambiguous paths still fail closed.
	matchesAt := func(index int, selector string, badge bool) bool {
		parts := strings.Split(selector, " > ")
		if len(parts) == 1 {
			return nodes[index].matches(selector, badge)
		}
		if len(parts) > 8 {
			return false
		}
		for p := len(parts) - 1; p >= 0; p-- {
			if index < 0 || parts[p] == "" || !(nodes[index].matches(parts[p], false) || nodes[index].kind == parts[p]) {
				return false
			}
			index = nodes[index].parent
		}
		return true
	}
	// resolve returns the visible nodes a selector names.
	resolve := func(selector string, badge bool) ([]int, error) {
		left, right, scoped := strings.Cut(selector, " >> ")
		if !scoped {
			var out []int
			for i, n := range nodes {
				if n.visible && matchesAt(i, selector, badge) {
					out = append(out, i)
				}
			}
			return out, nil
		}
		left, right = strings.TrimSpace(left), strings.TrimSpace(right)
		if left == "" || right == "" || strings.Contains(right, " >> ") {
			return nil, errors.New("native row selector must be ROW >> PART")
		}
		rows := map[int]bool{}
		for i, n := range nodes {
			if n.visible && matchesAt(i, left, false) {
				row := rowOf(nodes, i)
				if row < 0 {
					// Without a clickable row the scope would be the whole
					// screen; fail closed instead of widening it.
					return nil, errors.New("native row selector: ROW is not inside a clickable row")
				}
				rows[row] = true
			}
		}
		if len(rows) == 0 {
			return nil, nil
		}
		if len(rows) > 1 {
			return nil, errors.New("native row selector must match one row")
		}
		var row int
		for r := range rows {
			row = r
		}
		var out []int
		for i, n := range nodes {
			if n.visible && withinRow(nodes, i, row) && (n.matches(right, badge) || n.kind == right) {
				out = append(out, i)
			}
		}
		return out, nil
	}
	for _, marker := range required {
		found, err := resolve(marker, false)
		if err != nil {
			return androidNode{}, err
		}
		if len(found) == 0 {
			return androidNode{}, ErrNativeScreenMarkerAbsent
		}
	}
	find := func(selector string, forTap, badge bool) (androidNode, error) {
		candidates, err := resolve(selector, badge)
		if err != nil {
			return androidNode{}, err
		}
		return pickTarget(nodes, candidates, forTap, -1)
	}
	for field, value := range values {
		n, err := find(field, false, false)
		if err != nil || n.password || !n.matchesValue(value) {
			return androidNode{}, errors.New("native field value guard did not match")
		}
	}
	for selector, want := range checked {
		idx, err := resolve(selector, false)
		if err != nil || len(idx) != 1 {
			return androidNode{}, errors.New("native checked guard must match one visible element")
		}
		n := nodes[idx[0]]
		if !n.stateKnown {
			return androidNode{}, errors.New("Android UI source lacks selection state; update Mobile to 0.8.0 or later")
		}
		if !n.checkable || n.checked != want {
			return androidNode{}, errors.New("native checked guard did not match")
		}
	}
	if target == "" {
		return androidNode{}, nil
	}
	return find(target, tap, badged)
}

// pickTarget narrows selector matches to the one enabled element a read
// names, or for a tap the one enabled clickable element it activates. With
// scope >= 0 that element must lie inside node scope.
func pickTarget(nodes []androidNode, candidates []int, forTap bool, scope int) (androidNode, error) {
	if len(candidates) == 0 {
		return androidNode{}, fmt.Errorf("native target must match one visible enabled element: %w", ErrNativeTargetAbsent)
	}
	matches := map[int]bool{}
	named := map[int][]int{} // the matched elements behind each tap target
	for _, matched := range candidates {
		i := matched
		if !nodes[i].enabled {
			continue
		}
		if forTap {
			for !nodes[i].clickable && nodes[i].parent >= 0 {
				i = nodes[i].parent
			}
			if !nodes[i].clickable || !nodes[i].enabled {
				continue
			}
		}
		if scope >= 0 && !withinRow(nodes, i, scope) {
			continue
		}
		matches[i] = true
		named[i] = append(named[i], matched)
	}
	if forTap {
		// Compose can expose the same physical button twice, as clickable
		// parent and child. Collapse only nested targets with identical bounds;
		// separate or overlapping controls remain ambiguous.
		for child := range matches {
			for parent := nodes[child].parent; parent >= 0; parent = nodes[parent].parent {
				a, b := nodes[child], nodes[parent]
				if matches[parent] && a.x == b.x && a.y == b.y && a.w == b.w && a.h == b.h {
					delete(matches, parent)
				}
			}
		}
	}
	if len(matches) != 1 {
		return androidNode{}, errors.New("native target must match one visible enabled element")
	}
	for i := range matches {
		node := nodes[i]
		if forTap {
			for _, matched := range named[i] {
				if node.tapX, node.tapY, node.hasTap = tapPoint(nodes, matched, i); node.hasTap {
					return node, nil
				}
			}
			return androidNode{}, errors.New("native target is covered by another control inside it; nothing was tapped")
		}
		return node, nil
	}
	panic("unreachable")
}

// minTapGap is the smallest free width and height, in pixels, worth tapping.
const minTapGap = 8

// tapPoint chooses the pixel that activates button, the clickable element the
// matched element belongs to. That is button's centre, unless another
// clickable control inside button covers it: a tap there would press that
// control instead. Then it is the matched element's own centre, else the middle
// of its largest part that no such control covers, else nothing.
func tapPoint(nodes []androidNode, matched, button int) (float64, float64, bool) {
	b := nodes[button]
	var covers []androidNode
	for i := button + 1; i < len(nodes) && withinRow(nodes, i, button); i++ {
		n := nodes[i]
		// Compose can expose one button as nested nodes with the same bounds.
		if n.visible && n.clickable && (n.x != b.x || n.y != b.y || n.w != b.w || n.h != b.h) {
			covers = append(covers, n)
		}
	}
	covered := func(x, y float64) bool {
		for _, n := range covers {
			if x >= float64(n.x) && x < float64(n.x+n.w) && y >= float64(n.y) && y < float64(n.y+n.h) {
				return true
			}
		}
		return false
	}
	if x, y := b.point(); !covered(x, y) {
		return x, y, true
	}
	m := nodes[matched]
	left, top := max(m.x, b.x), max(m.y, b.y)
	right, bottom := min(m.x+m.w, b.x+b.w), min(m.y+m.h, b.y+b.h)
	if x, y := float64(left+right)/2, float64(top+bottom)/2; right > left && bottom > top && !covered(x, y) {
		return x, y, true
	}
	xs, ys := []int{left, right}, []int{top, bottom}
	for _, n := range covers {
		for _, x := range []int{n.x, n.x + n.w} {
			if x > left && x < right {
				xs = append(xs, x)
			}
		}
		for _, y := range []int{n.y, n.y + n.h} {
			if y > top && y < bottom {
				ys = append(ys, y)
			}
		}
	}
	slices.Sort(xs)
	slices.Sort(ys)
	// Between two neighbouring control edges a cell is either free or covered.
	best, bx, by := 0, 0.0, 0.0
	for i := 1; i < len(xs); i++ {
		for j := 1; j < len(ys); j++ {
			gap := min(xs[i]-xs[i-1], ys[j]-ys[j-1])
			x, y := float64(xs[i]+xs[i-1])/2, float64(ys[j]+ys[j-1])/2
			if gap >= minTapGap && gap > best && !covered(x, y) {
				best, bx, by = gap, x, y
			}
		}
	}
	return bx, by, best > 0
}

// matchAndroidInList checks markers and guards like matchAndroidChecked, then
// resolves "ITEM >> PART" inside one entry of a list: entries are the
// container's items as native_read_list groups them (one feed post, one
// message), ITEM (exact text, id or description) must appear in exactly one
// of them, and PART must name one visible enabled element inside that entry,
// for a tap the one clickable element it activates. It is for lists whose
// entries are not clickable rows, where "ROW >> PART" cannot tell apart the
// same control repeated in every entry. The chosen element's centre must lie
// inside the list, so a tap never lands on a toolbar drawn over its edge.
func matchAndroidInList(nodes []androidNode, required []string, target, container string, tap bool, values map[string]string, checked map[string]bool) (androidNode, error) {
	if _, err := matchAndroidChecked(nodes, required, "", false, false, values, checked); err != nil {
		return androidNode{}, err
	}
	item, part, scoped := strings.Cut(target, " >> ")
	item, part = strings.TrimSpace(item), strings.TrimSpace(part)
	if !scoped || item == "" || part == "" || strings.Contains(part, " >> ") {
		return androidNode{}, errors.New("a native_container target must be ITEM >> PART")
	}
	box, _, err := scrollContainer(nodes, container)
	if err != nil {
		return androidNode{}, err
	}
	list := -1
	for i, n := range nodes {
		if n.visible && (n.matches(container, false) || n.kind == container) {
			list = i
			break
		}
	}
	entry := -1
	for _, e := range listEntries(nodes, list, "items") {
		// UI source is in document order, so an entry's subtree is contiguous.
		for i := e; i < len(nodes) && withinRow(nodes, i, e); i++ {
			if nodes[i].visible && nodes[i].matches(item, false) {
				if entry >= 0 {
					return androidNode{}, errors.New("native list item must match one entry of native_container")
				}
				entry = e
				break
			}
		}
	}
	if entry < 0 {
		return androidNode{}, fmt.Errorf("native list item is not visible in native_container: %w", ErrNativeTargetAbsent)
	}
	var candidates []int
	for i := entry; i < len(nodes) && withinRow(nodes, i, entry); i++ {
		if n := nodes[i]; n.visible && (n.matches(part, false) || n.kind == part) {
			candidates = append(candidates, i)
		}
	}
	node, err := pickTarget(nodes, candidates, tap, entry)
	if err != nil {
		return androidNode{}, err
	}
	cx, cy := node.point()
	if cx < float64(box.x) || cx >= float64(box.x+box.w) || cy < float64(box.y) || cy >= float64(box.y+box.h) {
		return androidNode{}, fmt.Errorf("native target is outside native_container's visible area: %w", ErrNativeTargetAbsent)
	}
	return node, nil
}

// androidScreen reads and parses the current screen. If the phone was rotated
// since the last capture it refreshes the screen size and reads again.
func (c *Computer) androidScreen(app string) ([]androidNode, error) {
	source, err := c.nativeSource()
	if err != nil {
		return nil, err
	}
	nodes, err := androidTree(source, app, c.display.Width, c.display.Height)
	if !errors.Is(err, ErrNativeGeometry) {
		return nodes, err
	}
	was := c.display
	if _, err := c.capture(); err != nil {
		return nil, err
	}
	if c.display == was {
		return nil, ErrNativeGeometry
	}
	if source, err = c.nativeSource(); err != nil {
		return nil, err
	}
	return androidTree(source, app, c.display.Width, c.display.Height)
}

// supportsSelectionState reports Mobile >= 0.8.0 on ADB: the UI source
// carries checkable/checked/selected/scrollable.
func (c *Computer) supportsSelectionState() bool {
	return c.supportsNativeScreen() && c.lease.Device.Platform == "android" && slices.Contains(c.lease.Device.Capabilities, "selection_state")
}

const (
	selectionConfirmWindow = 2 * time.Second
	selectionPollInterval  = 200 * time.Millisecond
	scrollSettle           = 500 * time.Millisecond
)

func (c *Computer) androidNative(action, app string, required []string, target, text string, values map[string]string, opts NativeOptions) (string, error) {
	if !c.supportsNativeScreen() {
		return "", errors.New("Android UI source is unavailable")
	}
	selecting := action == "native_select"
	scrolling := action == "native_scroll_to"
	clearing := action == "native_clear"
	typing := action == "native_type" || action == "native_replace" || clearing
	if clearing && text != "" {
		return "", errors.New("native_clear does not accept input text")
	}
	tap := action == "native_tap" || action == "native_tap_badged" || action == "native_tap_if_present"
	if action == "native_assert" {
		if target != "" || text != "" {
			return "", errors.New("native_assert accepts screen markers only")
		}
	} else if !tap && !typing && !selecting && !scrolling && action != "native_read" {
		return "", errors.New("unsupported Android native action")
	}
	if action != "native_assert" && target == "" {
		return "", errors.New("native action requires one exact target")
	}
	if !scrolling && (opts.Direction != "" || opts.MaxSwipes != 0 || opts.Rows != "") {
		return "", errors.New("direction, max_swipes and native_rows are only valid for native_scroll_to")
	}
	inList := !scrolling && opts.Container != ""
	if inList && action != "native_tap" && action != "native_read" {
		return "", errors.New("native_container scopes only native_tap and native_read targets")
	}
	if typing {
		if err := checkAndroidInput(action, text, c.lease.Device.Capabilities); err != nil {
			return "", err
		}
	} else if text != "" {
		return "", errors.New("native read/tap/select/scroll does not accept input text")
	}
	if opts.State != nil && !selecting {
		return "", errors.New("native_state is only valid for native_select")
	}
	observeWith := func(checked map[string]bool) (androidNode, error) {
		nodes, err := c.androidScreen(app)
		if err != nil {
			return androidNode{}, err
		}
		if inList {
			return matchAndroidInList(nodes, required, target, opts.Container, tap, values, checked)
		}
		field, err := matchAndroidChecked(nodes, required, target, action == "native_tap_badged", tap, values, checked)
		if err == nil && action == "native_type" && field.focused {
			if _, ok := focusedAndroidField(nodes, field); !ok {
				return androidNode{}, errors.New("native typing requires one focused editable field")
			}
		}
		return field, err
	}
	observe := func() (androidNode, error) { return observeWith(opts.Checked) }
	if scrolling {
		return c.androidScrollTo(app, required, target, values, opts)
	}
	node, err := observe()
	if err != nil {
		return "", err
	}
	if action == "native_assert" {
		return "", nil
	}
	if node.password {
		return "", errors.New("secure Android fields are unavailable through ADB native actions")
	}
	if action == "native_read" {
		if len(node.value) > 4096 {
			return "", errors.New("native field exceeds the read limit")
		}
		return node.value, nil
	}
	tapX, tapY := node.point()
	if selecting {
		want := true
		if opts.State != nil {
			want = *opts.State
		}
		if !node.stateKnown {
			return "", errors.New("Android UI source lacks selection state; update Mobile to 0.8.0 or later")
		}
		if !node.checkable || !node.enabled {
			return "", errors.New("native_select target is not an enabled checkable element; scope it with ROW >> class")
		}
		if node.checked == want {
			return "unchanged", nil
		}
		var out any
		if err = c.invoke(c.ctx(), "mobile_action", map[string]any{"session_id": c.lease.ID, "action": "tap", "x": tapX / float64(c.display.Width), "y": tapY / float64(c.display.Height)}, &out); err != nil {
			return "", err
		}
		// The state often lands a frame or two after the tap. Re-read within a
		// bounded window; never tap again.
		deadline := time.Now().Add(selectionConfirmWindow)
		for {
			// Checked guards are preconditions: selecting one radio unchecks
			// another, so re-check only markers and value guards here.
			after, err := observeWith(nil)
			if err == nil && after.checked == want {
				return "changed", nil
			}
			if time.Now().After(deadline) {
				return "", errors.New("native selection tap was sent but the new state was not confirmed; inspect before retrying, no input replayed")
			}
			if err := c.sleep(selectionPollInterval); err != nil {
				return "", err
			}
		}
	}
	if typing && (!androidEditableClass(node.kind) || (action == "native_type" && node.value != "")) {
		return "", errors.New("native input requires a regular editable field; use replacement for nonempty text")
	}
	multiline := action == "native_type" && strings.Contains(text, "\n")
	if multiline && !node.multiline {
		return "", errors.New("native_type with line breaks requires a confirmed multiline Android field (Mobile 0.14.0+)")
	}
	var out any
	if err = c.invoke(c.ctx(), "mobile_action", map[string]any{"session_id": c.lease.ID, "action": "tap", "x": tapX / float64(c.display.Width), "y": tapY / float64(c.display.Height)}, &out); err != nil {
		return "", err
	}
	if !typing {
		return "", nil
	}
	focused, err := observe()
	if err != nil || !focused.focused || focused.password || (multiline && !focused.multiline) || focused.id != node.id || focused.kind != node.kind || focused.value != node.value {
		return "", errors.New("native field changed after focus; no text sent")
	}
	// Confirm the text landed in the field that was typed into. Its selector
	// may no longer match (a placeholder such as "Add a comment..." disappears
	// once text is in), so find the focused field instead and check it is the
	// same one. A guard on the edited field was a precondition; every other
	// marker and account guard is rechecked.
	rest := make(map[string]string, len(values))
	for field, value := range values {
		if field != target {
			rest[field] = value
		}
	}
	// A marker naming the edited field itself (often its placeholder) is
	// replaced by the focused-field check below.
	row, _, scoped := strings.Cut(target, " >> ")
	markers := make([]string, 0, len(required))
	for _, marker := range required {
		if marker == target || (scoped && marker == strings.TrimSpace(row)) || marker == focused.value || marker == focused.hint {
			continue
		}
		markers = append(markers, marker)
	}
	unconfirmed := errors.New("native field value was not confirmed after input")
	readField := func() (androidNode, error) {
		nodes, err := c.androidScreen(app)
		if err != nil {
			return androidNode{}, unconfirmed
		}
		if _, err := matchAndroidChecked(nodes, markers, "", false, false, rest, opts.Checked); err != nil {
			return androidNode{}, fmt.Errorf("native screen changed after input; inspect before retrying: %w", err)
		}
		field, ok := focusedAndroidField(nodes, focused)
		if !ok {
			return androidNode{}, unconfirmed
		}
		return field, nil
	}
	if action == "native_type" {
		return "", c.typeAndroidText(text, readField)
	}
	args := map[string]any{
		"session_id": c.lease.ID, "action": "text", "text": text, "replace": true,
		"expected_package": app, "expected_resource_id": node.id,
		"expected_current": focused.value, "expected_class": focused.kind,
		"expected_bounds": fmt.Sprintf("[%d,%d][%d,%d]", focused.x, focused.y, focused.x+focused.w, focused.y+focused.h),
	}
	if err = c.invoke(c.ctx(), "mobile_action", args, &out); err != nil {
		return "", err
	}
	field, err := readField()
	if err != nil {
		return "", err
	}
	if !field.matchesValue(text) {
		return "", unconfirmed
	}
	return "", nil
}

// maxReplaceBytes matches Mobile's replacement limit.
const maxReplaceBytes = 4096

// checkAndroidInput validates text for native_type, native_replace and
// native_clear before any input is dispatched.
func checkAndroidInput(action, text string, caps []string) error {
	clearing := action == "native_clear"
	if action == "native_type" {
		if len(text) == 0 || len(text) > 3000 {
			return errors.New("native_type requires 1-3000 bytes on Android")
		}
		if !plainASCII(strings.ReplaceAll(text, "\n", "")) {
			return errors.New("native_type accepts printable ASCII excluding percent and allows LF line breaks; use native_replace for single-line Unicode or percent")
		}
		return nil
	}
	if !slices.Contains(caps, "replace_text") {
		return errors.New("Mobile does not support verified text replacement")
	}
	if (!clearing && len(text) == 0) || len(text) > maxReplaceBytes {
		return fmt.Errorf("native_replace requires 1-%d bytes", maxReplaceBytes)
	}
	if !utf8.ValidString(text) {
		return errors.New("native_replace text must be valid UTF-8")
	}
	for _, r := range text {
		if (r < 32 && r != '\t') || r == 0x7f {
			return errors.New("native_replace text cannot contain line breaks or control characters")
		}
	}
	// Long or non-ASCII text may wrap and resize the field; older Mobile
	// rejected a resized field after a correct replacement.
	if (len(text) > 256 || !plainASCII(text)) && !slices.Contains(caps, "replace_text_resizable") {
		return errors.New("native_replace with Unicode or text over 256 bytes requires Mobile 0.11.0 or later (replace_text_resizable)")
	}
	return nil
}

func plainASCII(text string) bool {
	for _, r := range text {
		if r < 32 || r > 126 || r == '%' {
			return false
		}
	}
	return true
}

// androidEditableClass matches the regular field classes supported by Mobile's
// Android text replacement driver.
func androidEditableClass(kind string) bool {
	return strings.HasSuffix(kind, "EditText") ||
		strings.HasSuffix(kind, "AutoCompleteTextView") ||
		strings.HasSuffix(kind, "SearchView$SearchAutoComplete")
}

// focusedAndroidField returns the sole focused field if it is the one we
// typed into: same class, same resource ID when it has one, and
// otherwise the same left and right edges with an overlapping vertical range
// (the field may wrap the new text and grow up or down).
func focusedAndroidField(nodes []androidNode, was androidNode) (androidNode, bool) {
	var field androidNode
	for _, n := range nodes {
		if !n.focused {
			continue
		}
		if field.focused || n.password || !n.visible || !n.enabled || n.kind != was.kind || (was.multiline && !n.multiline) || !androidEditableClass(n.kind) {
			return androidNode{}, false
		}
		field = n
		if was.id != "" {
			if n.id != was.id {
				return androidNode{}, false
			}
			continue
		}
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		if n.id != "" || abs(n.x-was.x) > 2 || abs((n.x+n.w)-(was.x+was.w)) > 2 {
			return androidNode{}, false
		}
		if !(n.y < was.y+was.h && was.y < n.y+n.h) {
			return androidNode{}, false
		}
	}
	return field, field.focused
}

// androidScrollTo swipes inside one scrollable container until the target is
// visible. It never taps. It stops at the end of the list (no visible change
// after a swipe) or after MaxSwipes, returning ErrNativeTargetAbsent.
func (c *Computer) androidScrollTo(app string, required []string, target string, values map[string]string, opts NativeOptions) (string, error) {
	maxSwipes := opts.MaxSwipes
	if maxSwipes == 0 {
		maxSwipes = 8
	}
	if maxSwipes < 1 || maxSwipes > 20 || strings.TrimSpace(opts.Container) == "" {
		return "", errors.New("native_scroll_to needs native_container and 1-20 swipes")
	}
	direction := opts.Direction
	if direction == "" {
		direction = "down"
	}
	if direction != "down" && direction != "up" {
		return "", errors.New("native_scroll_to direction must be down or up")
	}
	if opts.Rows != "" && opts.Rows != "items" {
		return "", errors.New("native_scroll_to native_rows must be items")
	}
	last := ""
	for swipes := 0; ; swipes++ {
		nodes, err := c.androidScreen(app)
		if err != nil {
			return "", err
		}
		if opts.Rows == "items" {
			_, err = matchAndroidInList(nodes, required, target, opts.Container, false, values, opts.Checked)
		} else {
			_, err = matchAndroidChecked(nodes, required, target, false, false, values, opts.Checked)
		}
		if err == nil {
			return "visible", nil
		}
		if !errors.Is(err, ErrNativeTargetAbsent) {
			return "", err
		}
		box, signature, err := scrollContainer(nodes, opts.Container)
		if err != nil {
			return "", err
		}
		if signature == last {
			return "", fmt.Errorf("native target not found before the end of the list: %w", ErrNativeTargetAbsent)
		}
		if swipes == maxSwipes {
			return "", fmt.Errorf("native target not found after %d swipes: %w", maxSwipes, ErrNativeTargetAbsent)
		}
		last = signature
		// A 40% swipe keeps consecutive views overlapping, so no row can pass
		// between two reads.
		from, to := box.y+box.h*7/10, box.y+box.h*3/10
		if direction == "up" {
			from, to = to, from
		}
		cx := (float64(box.x) + float64(box.w)/2) / float64(c.display.Width)
		var out any
		if err := c.invoke(c.ctx(), "mobile_action", map[string]any{
			"session_id": c.lease.ID, "action": "swipe",
			"x": cx, "y": float64(from) / float64(c.display.Height),
			"to_x": cx, "to_y": float64(to) / float64(c.display.Height),
		}, &out); err != nil {
			return "", err
		}
		if err := c.sleep(scrollSettle); err != nil {
			return "", err
		}
	}
}

// scrollContainer resolves the one visible scrollable element named by
// selector and a signature of what is currently visible inside it.
func scrollContainer(nodes []androidNode, selector string) (androidNode, string, error) {
	match := -1
	for i, n := range nodes {
		if !n.visible || !(n.matches(selector, false) || n.kind == selector) {
			continue
		}
		if match >= 0 {
			return androidNode{}, "", errors.New("native_container must match one visible element")
		}
		match = i
	}
	if match < 0 {
		return androidNode{}, "", errors.New("native_container is not visible")
	}
	box := nodes[match]
	if !box.stateKnown {
		return androidNode{}, "", errors.New("Android UI source lacks selection state; update Mobile to 0.8.0 or later")
	}
	if !box.scrollable {
		return androidNode{}, "", errors.New("native_container is not scrollable")
	}
	var parts []string
	for i, n := range nodes {
		if i != match && n.visible && withinRow(nodes, i, match) {
			parts = append(parts, fmt.Sprintf("%s|%s|%s|%d", n.id, n.value, n.desc, n.y-box.y))
		}
	}
	return box, strings.Join(parts, "\n"), nil
}

// sleep waits without outliving the request context.
func (c *Computer) sleep(d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-c.ctx().Done():
		return c.ctx().Err()
	case <-timer.C:
		return nil
	}
}
