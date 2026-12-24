// Package som implements Set-of-Mark annotation for screenshots.
//
// SoM is a grounding aid for vision-language models that aren't
// trained for pixel-precise GUI understanding. Instead of asking the
// model "what are the x,y coordinates of the login button?", we:
//
//  1. Enumerate interactive DOM elements in the viewport via read-only JS.
//  2. Paint a small colored numeric badge at the top-left of each
//     element's bounding box on the screenshot (server-side composite;
//     the page DOM is never modified).
//  3. Let the agent say "click label 7" — we look up bbox #7 and
//     dispatch the click at its center.
//
// The model reads labels (text) instead of estimating pixels. No
// coordinate guessing, no positional priors biting us.
//
// The Computer app keeps SoM enabled by default so agents can click
// visible labels instead of guessing pixel coordinates.
package som

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"strconv"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/hittest"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Element is one enumerated interactive target on the current page.
// Populated by running EnumScript inside the page's main world; the
// coordinates are in viewport space (same space clicks dispatch in).
type Element struct {
	ID                string                  `json:"id"`
	Label             int                     `json:"label"` // assigned by Enumerate in order
	X                 int                     `json:"x"`
	Y                 int                     `json:"y"`
	W                 int                     `json:"w"`
	H                 int                     `json:"h"`
	Tag               string                  `json:"tag"`
	Role              string                  `json:"role,omitempty"`
	Text              string                  `json:"text,omitempty"`
	AccessibleName    string                  `json:"accessible_name,omitempty"`
	Type              string                  `json:"type,omitempty"`
	Placeholder       string                  `json:"placeholder,omitempty"`
	Checked           *bool                   `json:"checked,omitempty"`
	Indeterminate     bool                    `json:"indeterminate,omitempty"`
	CurrentValue      *string                 `json:"current_value,omitempty"`
	Pattern           string                  `json:"pattern,omitempty"`
	FormatHint        string                  `json:"format_hint,omitempty"`
	DateLike          bool                    `json:"date_like,omitempty"`
	Validity          *computer.FieldValidity `json:"validity,omitempty"`
	Disabled          bool                    `json:"disabled"`
	Loading           bool                    `json:"loading"`
	TargetLoading     bool                    `json:"target_loading"`
	ContainerLoading  bool                    `json:"container_loading"`
	PageLoadingCount  int                     `json:"page_loading_indicators"`
	Dangerous         bool                    `json:"dangerous"`
	Effect            string                  `json:"effect,omitempty"`
	DestructiveEffect string                  `json:"destructive_effect,omitempty"`
}

// Center returns the pixel at the center of the element's bbox —
// the point a click(label=N) should dispatch to.
func (e Element) Center() (int, int) {
	return e.X + e.W/2, e.Y + e.H/2
}

// EnumScript is injected into the page's main world via
// chromedp.Evaluate. It returns a JSON array of visible interactive
// elements, capped at 50, ranked by an importance score (element
// type weight × area-tiebreaker) so the most likely click targets
// get the lowest labels.
//
// Smarts beyond a flat selector list — these matter on
// component-heavy UIs (Patreon, Notion, Linear, Twitter):
//
//	Nested-clickable dedup. <div onclick><input/></div> emits one
//	label (the input), not two — agents historically picked the
//	wrong one. Same for <button><svg/></button>: just the button.
//
//	Occlusion-aware. Modal overlays (Patreon's GDPR popup, Twitter's
//	"What's happening" toast) hide elements behind them at click-time
//	but the DOM still enumerates them. We sample
//	document.elementFromPoint at each candidate's center; if a
//	different element is on top, the candidate is hidden and we
//	drop it. The agent sees only what it can actually click.
//
//	Type-weighted ranking. Pure area-DESC put gigantic background
//	containers at label=1. Now: inputs/selects/textareas (5) >
//	buttons (4) > anchors (3) > role=button/link (2) > generic
//	onclick/tabindex (1). Area is the within-tier tiebreaker.
//
// The only page state retained is a non-enumerable window-side cache of stable
// target identities and their last non-loading accessible names. The DOM is
// never mutated, so page MutationObservers are not disturbed.
const EnumScript = `
(function() {
` + hittest.Script + `
  var selectors = [
    'a[href]','button','input:not([type=hidden])','select','textarea',
    '[role=button]','[role=link]','[role=menuitem]','[role=tab]',
    '[role=checkbox]','[role=radio]','[role=switch]','[role=combobox]',
    '[role=option]','[role=treeitem]','[role=textbox]','[role=searchbox]',
    // Calendar widgets frequently expose days only as ARIA gridcells. These
    // are actionable semantic targets when direct masked-date entry fails.
    '[role=gridcell]',
    // contenteditable catches Slate.js / Lexical / ProseMirror /
    // TinyMCE / Quill / etc. rich-text editors. Patreon's body
    // editor in particular is a contenteditable div with no role.
    '[contenteditable=true]','[contenteditable=""]',
    // Upload libraries often use visible <a>/<span data-trigger="file-input-id">
    // controls next to a hidden input[type=file]. They are the visual target
    // agents can see; upload_file(label=N) resolves them to the hidden input.
    '[data-trigger]',
    '[onclick]','[tabindex]:not([tabindex="-1"])'
  ];
  var vw = window.innerWidth, vh = window.innerHeight;

  var somState = window.__aptevaComputerSOM;
  if (!somState) {
    somState = {names: Object.create(null), targets: Object.create(null)};
    try { Object.defineProperty(window, '__aptevaComputerSOM', {value: somState, configurable: true}); }
    catch (e) { window.__aptevaComputerSOM = somState; }
  }
  somState.targets = Object.create(null);
  // Which element holds each id, so a repeated key never hands a live
  // element's id to its neighbour when rows are added or removed.
  if (!somState.ids) { somState.ids = new WeakMap(); somState.owners = Object.create(null); }

  function clean(v) { return String(v || '').replace(/\s+/g, ' ').trim(); }

  // Prefer application-authored identity attributes, then fall back to a
  // structural path. This survives React/Vue replacing a button node while
  // remaining stable for the lifetime of the current document.
  var keyAttrs = ['id','data-testid','data-test','data-qa','name'];
  var keyCounts = new Map(), rootKeys = new Map();
  function keyCount(root, key) {
    var counts = keyCounts.get(root);
    if (!counts) {
      counts = Object.create(null);
      var nodes = root.querySelectorAll('[id],[data-testid],[data-test],[data-qa],[name]');
      for (var i = 0; i < nodes.length; i++) {
        for (var a = 0; a < keyAttrs.length; a++) {
          var v = clean(nodes[i].getAttribute(keyAttrs[a]));
          if (v) counts[keyAttrs[a] + ':' + v] = (counts[keyAttrs[a] + ':' + v] || 0) + 1;
        }
      }
      keyCounts.set(root, counts);
    }
    return counts[key] || 0;
  }
  // Identical components repeat the same markup in separate shadow roots or
  // frames, so their keys are scoped by the element that hosts them.
  function rootKey(root) {
    if (root === document) return '';
    if (!rootKeys.has(root)) {
      rootKeys.set(root, '');
      var host = apParent(root);
      if (host) rootKeys.set(root, targetKey(host).key + '>>');
    }
    return rootKeys.get(root);
  }
  // Repeated keys (a data-testid on every row, a radio group's name) do not
  // identify one element. Only those gain a structural part.
  function targetKey(el) {
    var root = el.getRootNode(), scope = rootKey(root), own = '';
    for (var ai = 0; ai < keyAttrs.length && !own; ai++) {
      var av = clean(el.getAttribute && el.getAttribute(keyAttrs[ai]));
      if (av) own = keyAttrs[ai] + ':' + av;
    }
    if (own && keyCount(root, own) === 1) return {base: scope + own, key: scope + own};
    var parts = [];
    for (var n = el; n && n.nodeType === 1 && parts.length < 12; n = n.parentElement) {
      if (own && n !== el && n.id && keyCount(root, 'id:' + clean(n.id)) === 1) { parts.push('id:' + clean(n.id)); break; }
      var tag = (n.tagName || '').toLowerCase();
      var index = 1;
      for (var p = n.previousElementSibling; p; p = p.previousElementSibling) {
        if (p.tagName === n.tagName) index++;
      }
      parts.push(tag + ':nth-of-type(' + index + ')');
    }
    var path = 'path:' + parts.reverse().join('>');
    return own ? {base: scope + own, key: scope + own + '|' + path} : {base: '', key: scope + path};
  }
  function targetID(el) {
    var k = targetKey(el), base = String(location.pathname || '') + '|' + k.base;
    var held = k.base && somState.ids.get(el);
    if (held && held.base === base) return held.id;
    var id = compactID(k.key), taken;
    for (var n = 2; n < 50; n++) {
      taken = somState.owners[id] && somState.owners[id].deref();
      if (!taken || taken === el || !taken.isConnected) break;
      id = compactID(k.key + '#' + n);
    }
    somState.owners[id] = new WeakRef(el);
    somState.ids.set(el, {base: base, id: id});
    return id;
  }
  function compactID(key) {
    var hash = 2166136261;
    var scoped = String(location.pathname || '') + '|' + key;
    for (var i = 0; i < scoped.length; i++) {
      hash ^= scoped.charCodeAt(i);
      hash = Math.imul(hash, 16777619);
    }
    return 'som_' + (hash >>> 0).toString(36);
  }
  function labelledBy(el) {
    var ids = clean(el.getAttribute && el.getAttribute('aria-labelledby'));
    if (!ids) return '';
    var doc = el.ownerDocument || document;
    return clean(ids.split(/\s+/).map(function(id) {
      var node = doc.getElementById(id);
      return node ? (node.innerText || node.textContent || '') : '';
    }).join(' '));
  }
  function associatedLabel(el) {
    if (!el) return '';
    var doc = el.ownerDocument || document;
    if (el.id) {
      try {
        var lab = doc.querySelector('label[for="' + CSS.escape(el.id) + '"]');
        if (lab) return clean(lab.innerText || lab.textContent);
      } catch (e) {}
    }
    var closest = el.closest && el.closest('label');
    return closest ? clean(closest.innerText || closest.textContent) : '';
  }
  function adjacentRowLabel(el) {
    if (!el || !el.matches || !el.matches('input[type="checkbox"],input[type="radio"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]')) return '';
    var selector = 'input[type="checkbox"],input[type="radio"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]';
    var best = '';
    for (var row = el.parentElement, depth = 0; row && depth < 5; row = row.parentElement, depth++) {
      var rect = row.getBoundingClientRect();
      if (rect.height > 140 || rect.width > Math.min(window.innerWidth, 1200)) break;
      var controls = row.querySelectorAll(selector);
      if (controls.length !== 1 || controls[0] !== el) continue;
      var label = clean(row.innerText || row.textContent || '');
      if (label && label.length <= 180) { best = label; break; }
    }
    return best;
  }
  function accessibleName(el) {
    return clean((el.getAttribute && el.getAttribute('aria-label')) || labelledBy(el) ||
      associatedLabel(el) || adjacentRowLabel(el) || (el.getAttribute && el.getAttribute('title')) || el.innerText || el.textContent ||
      el.value || (el.getAttribute && el.getAttribute('alt')) ||
      (el.getAttribute && el.getAttribute('aria-placeholder')) ||
      (el.getAttribute && el.getAttribute('placeholder')) ||
      (el.getAttribute && el.getAttribute('data-placeholder')) ||
      (el.getAttribute && el.getAttribute('data-text')) || '');
  }
  function formatFromShape(shape) {
    var s = clean(shape).toLowerCase();
    if (!s) return '';
    s = s.replace(/year/g, 'yyyy').replace(/month/g, 'mm').replace(/day/g, 'dd');
    if (/y{2,4}[^a-z0-9]+m{1,2}[^a-z0-9]+d{1,2}/.test(s)) return 'yyyy-mm-dd';
    if (/m{1,2}[^a-z0-9]+d{1,2}[^a-z0-9]+y{2,4}/.test(s)) return 'mm/dd/yyyy';
    if (/d{1,2}[^a-z0-9]+m{1,2}[^a-z0-9]+y{2,4}/.test(s)) return 'dd/mm/yyyy';
    return '';
  }
  function fieldMetadata(el, name) {
    var tag = String(el.tagName || '').toLowerCase();
    if (tag !== 'input' && tag !== 'textarea' && tag !== 'select') return null;
    if (String(el.type || '').toLowerCase() === 'password') return null;
    var type = clean(el.type).toLowerCase();
    var placeholder = clean(el.getAttribute('placeholder'));
    var pattern = clean(el.getAttribute('pattern'));
    var current = String(el.value || '');
    var hint = type === 'date' ? 'yyyy-mm-dd' : (type === 'datetime-local' ? 'yyyy-mm-ddThh:mm' :
      formatFromShape(placeholder) || formatFromShape(pattern));
    if (!hint && /^\d{4}-\d{1,2}-\d{1,2}$/.test(current)) hint = 'yyyy-mm-dd';
    if (!hint) {
      var m = current.match(/^(\d{1,2})\/(\d{1,2})\/(\d{4})$/);
      if (m && Number(m[1]) > 12) hint = 'dd/mm/yyyy';
      else if (m && Number(m[2]) > 12) hint = 'mm/dd/yyyy';
    }
    var semantic = clean(name + ' ' + placeholder + ' ' + pattern).toLowerCase();
    var dateLike = type === 'date' || type === 'datetime-local' ||
      (/^(text|search|tel|)$/.test(type) && (!!hint || /\b(date|day|month|year|datum|fecha|data)\b/.test(semantic) || /[mdy]{1,4}\s*[\/.\-]\s*[mdy]{1,4}/i.test(semantic)));
    if (!dateLike) return {placeholder:placeholder,current_value:current.slice(0,4096),pattern:pattern,format_hint:type === 'time' ? 'HH:mm' : '',date_like:false};
    if (!hint) {
      var lang = String(el.lang || document.documentElement.lang || navigator.language || '').toLowerCase();
      if (lang) hint = lang === 'en-us' || lang.indexOf('en-us-') === 0 ? 'mm/dd/yyyy' : 'dd/mm/yyyy';
    }
    var validity = el.validity ? {
      valid: !!el.validity.valid, bad_input: !!el.validity.badInput,
      pattern_mismatch: !!el.validity.patternMismatch, type_mismatch: !!el.validity.typeMismatch,
      range_underflow: !!el.validity.rangeUnderflow, range_overflow: !!el.validity.rangeOverflow,
      step_mismatch: !!el.validity.stepMismatch, value_missing: !!el.validity.valueMissing,
      message: clean(el.validationMessage)
    } : null;
    return {placeholder:placeholder,current_value:current,pattern:pattern,format_hint:hint,date_like:true,validity:validity};
  }
  function isVisible(el, styleWin) {
    if (!el || !el.getBoundingClientRect) return false;
    var r = el.getBoundingClientRect(), s;
    try { s = styleWin.getComputedStyle(el); } catch (e) { return false; }
    if (r.width < 2 || r.height < 2) return false;
    try {
      if (el.checkVisibility && !el.checkVisibility({checkOpacity:true, checkVisibilityCSS:true})) return false;
    } catch (e) {}
    for (var node = el; node && node.nodeType === 1; node = node.parentElement) {
      try { s = styleWin.getComputedStyle(node); } catch (e) { return false; }
      if (s.display === 'none' || s.visibility === 'hidden' || parseFloat(s.opacity || '1') < 0.1) return false;
    }
    return true;
  }
  function loadingMarker(node) {
    if (!node || !node.getAttribute) return false;
    if (node.getAttribute('aria-busy') === 'true' || node.getAttribute('data-loading') === 'true' || node.getAttribute('data-state') === 'loading') return true;
    var cls = clean(node.className).toLowerCase();
    return /(^|[-_\s])(loading|is-loading|pending)([-_\s]|$)/.test(cls);
  }
  function targetLoading(el, styleWin) {
    if (loadingMarker(el)) return true;
    var indicators = el.querySelectorAll ? el.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"]') : [];
    for (var i = 0; i < indicators.length; i++) if (isVisible(indicators[i], styleWin)) return true;
    var selector = 'button,input,select,textarea,[role="button"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]';
    for (var row = el.parentElement, depth = 0; row && depth < 3; row = row.parentElement, depth++) {
      var rect = row.getBoundingClientRect();
      if (rect.height > 140 || rect.width > Math.min(window.innerWidth, 1200)) break;
      var controls = row.querySelectorAll(selector);
      if (controls.length !== 1 || controls[0] !== el) continue;
      if (loadingMarker(row)) return true;
      var rowIndicators = row.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"]');
      for (var j = 0; j < rowIndicators.length; j++) if (isVisible(rowIndicators[j], styleWin)) return true;
      break;
    }
    return false;
  }
  function containerLoading(el) {
    for (var node = el && el.parentElement; node && node !== node.ownerDocument.documentElement; node = node.parentElement) {
      if (loadingMarker(node)) return true;
    }
    return false;
  }
  // One page-wide count per document: running it for every candidate made
  // large pages take most of a second per screenshot.
  var pageLoadingCounts = new Map();
  function pageLoadingIndicators(doc, styleWin) {
    if (pageLoadingCounts.has(doc)) return pageLoadingCounts.get(doc);
    var nodes = doc.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"],[aria-busy="true"]'), count = 0;
    for (var i = 0; i < nodes.length; i++) if (isVisible(nodes[i], styleWin)) count++;
    pageLoadingCounts.set(doc, count);
    return count;
  }
  function destructiveEffect(name, text, tag, role, el) {
    var inputType = clean(el && el.type).toLowerCase();
    var actionable = tag === 'button' || tag === 'a' || role === 'button' || role === 'menuitem' || role === 'link' ||
      (tag === 'input' && (inputType === 'button' || inputType === 'submit' || inputType === 'reset'));
    // Content surfaces may legitimately be named "Post body", "Send a
    // message", etc. Risk describes activating a consequential control, not
    // editing a draft, so editable targets are never classified here.
    if (!actionable || (el && el.isContentEditable) || role === 'textbox' || role === 'searchbox') return '';
    // Consequence belongs to the control's own accessible name. Descendant or
    // surrounding editor copy ("post", "publish date", help text) must not
    // turn a navigation/configuration control into an external commit.
    var semantic = clean(name).toLowerCase();
    if (/^(create|new|edit|view|open)\s+(a\s+)?post\b/.test(semantic) || /^(publish|schedule)\s+(date|time)\b/.test(semantic)) return '';
    if (/^(schedule|confirm schedule|schedule post|schedule publication|publish later)(\b|$)/.test(semantic)) return 'schedule_publish';
    if (/^(publish|publish now|post now)(\b|$)/.test(semantic)) return 'immediate_publish';
    if (/^(delete|destroy|erase|remove permanently)(\b|$)/.test(semantic)) return 'destructive_delete';
    if (/^(send|send now)(\b|$)/.test(semantic)) return 'immediate_send';
    if (/^(pay|payout|purchase|buy|checkout|place order|withdraw)(\b|$)/.test(semantic)) return 'financial_action';
    if (/^(grant access|revoke access|change permissions|make admin|remove admin)(\b|$)/.test(semantic)) return 'permission_change';
    if (/^(deactivate account|close account|transfer account)(\b|$)/.test(semantic)) return 'account_change';
    return '';
  }
  function semanticEffect(name, text, tag, role, el) {
    var dangerous = destructiveEffect(name, text, tag, role, el);
    if (dangerous) return dangerous;
    var semantic = clean(name).toLowerCase();
    if ((el && el.isContentEditable) || role === 'textbox' || role === 'searchbox') return 'edit_draft';
    if ((el && (el.getAttribute('aria-haspopup') || el.getAttribute('aria-controls'))) || /^(free access|paid access|more options|action menu)\b/.test(semantic)) return 'open_configuration';
    if (/^(create|new|view|open)\s+(a\s+)?post\b/.test(semantic) || /^(publish|schedule)\s+(date|time)\b/.test(semantic)) return 'navigation_only';
    if (tag === 'button' || tag === 'a' || role === 'button' || role === 'link' || role === 'menuitem') return 'navigation_only';
    return '';
  }

  // priority: lower number = wrapper / generic, higher = real input
  // element. Used for both sort ranking and contains-dedup.
  function priority(tag, role, el) {
    // contenteditable counts as a top-tier text input — it's the
    // body of rich editors (Slate/Lexical/ProseMirror).
    if (el && el.isContentEditable) return 5;
    if (tag === 'input' || tag === 'textarea' || tag === 'select') return 5;
    if (role === 'textbox' || role === 'searchbox') return 5;
    if (tag === 'button') return 4;
    if (tag === 'a') return 3;
    if (role === 'button' || role === 'link' || role === 'menuitem' ||
        role === 'tab' || role === 'checkbox' || role === 'radio' ||
        role === 'switch' || role === 'combobox' || role === 'option' ||
        role === 'treeitem' || role === 'gridcell') return 2;
    return 1; // bare onclick / tabindex
  }

  // ─── Pass 1: gather all visible candidates ───────────────────
  // Walks: main document + every same-origin iframe + open shadow
  // roots, nested to any practical depth. Cookie banners
  // (Cookiebot, OneTrust, Patreon's own banner) frequently render
  // inside iframes/shadow trees; without this walk their buttons
  // are invisible to the agent.
  var candidates = [];
  var seen = new WeakSet();

  // gatherFrom — collect candidates from a Document or ShadowRoot.
  // Coordinates returned by getBoundingClientRect on elements
  // INSIDE a same-origin iframe are LOCAL to that iframe's
  // viewport; offsetX/offsetY translate them into main-viewport
  // pixels so the agent's click coordinates map correctly.
  // clip is the part of the main viewport the frame can show.
  // styleWin is the window scope used for getComputedStyle —
  // matters because the iframe's own window has its own CSSOM.
  function gatherFrom(root, offsetX, offsetY, styleWin, clip) {
    for (var si = 0; si < selectors.length; si++) {
      var els;
      try { els = root.querySelectorAll(selectors[si]); } catch (e) { continue; }
      for (var ei = 0; ei < els.length; ei++) {
        var el = els[ei];
        if (seen.has(el)) continue;
        seen.add(el);
        var r;
        try { r = el.getBoundingClientRect(); } catch (e) { continue; }
        if (r.width < 4 || r.height < 4) continue;
        // Cull post-translation against main viewport.
        var rLeft = r.left + offsetX;
        var rTop = r.top + offsetY;
        var rRight = r.right + offsetX;
        var rBottom = r.bottom + offsetY;
        if (rRight <= clip.left || rBottom <= clip.top) continue;
        if (rLeft >= clip.right || rTop >= clip.bottom) continue;
        var style;
        try { style = styleWin.getComputedStyle(el); } catch (e) { continue; }
        if (style.visibility === 'hidden' || style.display === 'none') continue;
        if (parseFloat(style.opacity) < 0.1) continue;
        var x = Math.round(Math.max(clip.left, rLeft));
        var y = Math.round(Math.max(clip.top, rTop));
        var w = Math.round(Math.min(clip.right, rRight)) - x;
        var h = Math.round(Math.min(clip.bottom, rBottom)) - y;
        // Fractional rectangles can pass the raw visibility checks above but
        // round down to a zero-sized viewport intersection. Do not spend SOM
        // labels on controls that have no usable click area after clipping.
        if (w < 4 || h < 4) continue;
        var stableID = targetID(el);
        var name = accessibleName(el);
        var password = String(el.type || '').toLowerCase() === 'password';
        var text = (el.innerText || (!password && el.value) || name ||
                    el.getAttribute('aria-placeholder') ||
                    el.getAttribute('placeholder') ||
                    el.getAttribute('data-placeholder') ||
                    el.getAttribute('data-text') ||
                    '').trim();
        // Rich-text editors (Slate.js, Lexical, ProseMirror) render
        // their placeholder via a CSS ::before pseudo-element instead
        // of any DOM attribute — el.innerText is empty until the
        // user types. Read the computed pseudo-element content so the
        // agent sees "Start writing..." / "Type here" / etc. on the
        // body-editor label and can recognise it as a textbox.
        if (!text && (el.isContentEditable || (el.getAttribute && el.getAttribute('role') === 'textbox'))) {
          try {
            var pseudo = styleWin.getComputedStyle(el, '::before');
            var content = pseudo && pseudo.content;
            if (content && content !== 'none' && content !== 'normal' && content !== '""' && content !== "''") {
              // CSS content values are quoted ("Start writing…"). Strip
              // the surrounding quotes; ignore counter/var() shapes.
              var stripped = content.replace(/^attr\(.+\)$/, '');
              if (/^["'][\s\S]*["']$/.test(stripped)) {
                text = stripped.slice(1, -1).trim();
              }
            }
          } catch (e) { /* cross-origin or detached */ }
        }
        if (text.length > 40) text = text.substr(0, 40);
        var tag = el.tagName.toLowerCase();
        var role = el.getAttribute('role') || '';
        var field = fieldMetadata(el, name);
        var ariaChecked = el.getAttribute('aria-checked');
        var nativeCheck = tag === 'input' && /^(checkbox|radio)$/.test(el.type);
        var mixed = !!el.indeterminate || ariaChecked === 'mixed';
        var checked = mixed ? null : (nativeCheck ? !!el.checked : (ariaChecked === 'true' ? true : (ariaChecked === 'false' ? false : null)));
        var disabled = !!(el.disabled || (el.matches && el.matches(':disabled')) ||
          el.getAttribute('aria-disabled') === 'true' || (el.closest && el.closest('[inert]')));
        var targetBusy = targetLoading(el, styleWin);
        var containerBusy = containerLoading(el);
        var pageBusy = pageLoadingIndicators(el.ownerDocument || document, styleWin);
		// Spinners commonly replace the visible text while autosave is active.
		// Preserve the last stable semantic name for the same logical control.
		if (targetBusy && !name && somState.names[stableID]) name = somState.names[stableID];
		if (!targetBusy && name) somState.names[stableID] = name;
        var effect = destructiveEffect(name, text, tag, role, el);
        var semantic = semanticEffect(name, text, tag, role, el);
        candidates.push({
          el: el, id: stableID, x: x, y: y, w: w, h: h,
          tag: tag, role: role, text: text, accessible_name: name,
          type: el.type || '',
          placeholder: field ? field.placeholder : '', current_value: field ? field.current_value : null,
          pattern: field ? field.pattern : '', format_hint: field ? field.format_hint : '',
          checked: checked, indeterminate: mixed, date_like: !!(field && field.date_like), validity: field ? field.validity : null,
          disabled: disabled, loading: targetBusy, target_loading: targetBusy,
          container_loading: containerBusy, page_loading_indicators: pageBusy,
          dangerous: effect !== '', effect: semantic, destructive_effect: effect,
          prio: priority(tag, role, el)
        });
      }
    }
  }

  // Cross-origin frames expose no contentDocument and closed shadow roots no
  // shadowRoot; both stay invisible here and are left to the AX walk.
  function walk(root, offsetX, offsetY, styleWin, clip, depth) {
    gatherFrom(root, offsetX, offsetY, styleWin, clip);
    if (depth >= 12) return;
    var nodes = root.querySelectorAll('*');
    for (var i = 0; i < nodes.length; i++) {
      var node = nodes[i];
      if (node.shadowRoot) walk(node.shadowRoot, offsetX, offsetY, styleWin, clip, depth + 1);
      if (node.tagName !== 'IFRAME') continue;
      var doc, win;
      try { doc = node.contentDocument; win = node.contentWindow; } catch (e) { continue; }
      if (!doc || !win) continue;
      var r = node.getBoundingClientRect();
      if (r.width < 4 || r.height < 4) continue;
      var fx = offsetX + r.left + node.clientLeft, fy = offsetY + r.top + node.clientTop;
      var inner = {left: Math.max(clip.left, fx), top: Math.max(clip.top, fy),
        right: Math.min(clip.right, fx + node.clientWidth), bottom: Math.min(clip.bottom, fy + node.clientHeight)};
      if (inner.right <= inner.left || inner.bottom <= inner.top) continue;
      walk(doc, fx, fy, win, inner, depth + 1);
    }
  }
  walk(document, 0, 0, window, {left: 0, top: 0, right: vw, bottom: vh}, 0);

  // ─── Pass 1.5: modal-aware suppression ───────────────────────
  // When a modal/dialog is open, the page-behind-it is visually
  // covered but the DOM still enumerates it. Sidebar buttons and
  // background controls are technically still clickable (a click
  // there closes most modals via outside-click) but they're NEVER
  // the right next action for an agent navigating the modal flow.
  //
  // Concrete bug we hit: agent opening Patreon's video-embed
  // dialog typed the URL into a sidebar's "Paid access" radio
  // (which has the same input-tier badge color) instead of the
  // dialog's URL field, because both labels were equally available
  // and the dialog one wasn't visually privileged.
  //
  // Detection: look for an explicit dialog container. If found,
  // drop candidates whose center isn't inside its bbox. Heuristics:
  //   1. [role=dialog] — the canonical signal
  //   2. [aria-modal="true"] — same intent, different attr
  //   3. <dialog open> — native HTML dialog element
  //
  // We deliberately do NOT use a generic "fixed-position big-box"
  // heuristic — it false-positives on toolbars, footers, sidebars.
  // If the page doesn't expose a real dialog role, we leave the
  // map untouched (agents still recover via skill / coordinate
  // fallback).
  function findActiveModal() {
    var candidates = [];
    var nodes = document.querySelectorAll('[role=dialog],[aria-modal="true"],dialog[open]');
    for (var i = 0; i < nodes.length; i++) {
      var n = nodes[i];
      var r = n.getBoundingClientRect();
      // Visible + non-trivial size + on-screen
      if (r.width < 100 || r.height < 80) continue;
      if (r.right <= 0 || r.bottom <= 0 || r.left >= vw || r.top >= vh) continue;
      var s = window.getComputedStyle(n);
      if (s.visibility === 'hidden' || s.display === 'none' || parseFloat(s.opacity) < 0.1) continue;
      // Some sites use role=dialog for persistent page regions. Amazon's
      // desktop search filters are one example: the sidebar is a 7,000px-tall
      // dialog whose center is far below the viewport. Treat aria-modal and
      // native dialogs as authoritative, but require a plain role=dialog to
      // be centered in the viewport before suppressing the rest of the page.
      var strongModal = n.getAttribute('aria-modal') === 'true' ||
                        (n.tagName.toLowerCase() === 'dialog' && n.hasAttribute('open'));
      if (!strongModal) {
        var centerX = r.left + r.width / 2;
        var centerY = r.top + r.height / 2;
        if (centerX < 0 || centerX > vw || centerY < 0 || centerY > vh) continue;
      }
      candidates.push({el: n, rect: r, area: r.width * r.height});
    }
    if (candidates.length === 0) return null;
    // Multiple modals stacked? Prefer the one with HIGHEST z-index.
    candidates.sort(function(a, b){
      var za = parseInt(window.getComputedStyle(a.el).zIndex, 10) || 0;
      var zb = parseInt(window.getComputedStyle(b.el).zIndex, 10) || 0;
      if (zb !== za) return zb - za;
      // Equal stacking: the later sibling is painted on top.
      if (a.el.contains(b.el) || b.el.contains(a.el)) return 0;
      return a.el.compareDocumentPosition(b.el) & Node.DOCUMENT_POSITION_FOLLOWING ? 1 : -1;
    });
    return candidates[0];
  }
  // Component libraries render a dialog's dropdowns and menus in a portal at
  // the end of <body>, outside the dialog element. Those belong to the modal
  // flow: either a control in the dialog names them, or they are an open
  // positioned popup that follows the dialog in the document. Hit testing
  // below still drops anything the dialog covers.
  function modalPopup(modal, el) {
    for (var n = el; n && n !== document; n = apParent(n)) {
      if (n.nodeType !== 1 || !n.matches('[role=listbox],[role=menu],[role=tree],[role=grid],[role=dialog],[popover]')) continue;
      if (n.id) {
        var owner = modal.querySelector('[aria-controls~="' + CSS.escape(n.id) + '"],[aria-owns~="' + CSS.escape(n.id) + '"]');
        if (owner) return true;
      }
      if (!(modal.compareDocumentPosition(n) & Node.DOCUMENT_POSITION_FOLLOWING)) continue;
      for (var p = n; p && p !== document.body && p.nodeType === 1; p = p.parentElement) {
        var position = window.getComputedStyle(p).position;
        if (position === 'fixed' || position === 'absolute') return true;
      }
    }
    return false;
  }
  var activeModal = findActiveModal();
  if (activeModal) {
    candidates = candidates.filter(function(c) {
      // DOM containment is the reliable ownership signal. Geometry alone is
      // unsafe: large dialogs often overlap page controls beneath them, and
      // those obscured controls must not receive labels merely because their
      // centers fall inside the dialog rectangle.
      return apContains(activeModal.el, c.el) || modalPopup(activeModal.el, c.el);
    });
  }

  // ─── Pass 2: nested-clickable dedup ──────────────────────────
  // Drop a candidate if it CONTAINS another candidate of equal or
  // higher priority (the contained one is the more specific target,
  // so the wrapper is redundant). Also drop a candidate if it is
  // CONTAINED in another candidate of strictly higher priority (the
  // outer is the real target; the inner is decorative — e.g. a
  // tabindex span inside a button).
  var byElement = new Map();
  candidates.forEach(function(c) { byElement.set(c.el, c); });
  candidates.forEach(function(inner) {
    for (var n = apParent(inner.el); n; n = apParent(n)) {
      var outer = byElement.get(n);
      if (!outer) continue;
      if (inner.prio >= outer.prio) outer.dominated = true;  // outer is a wrapper
      else inner.dominated = true;  // inner is decorative inside a stronger target
    }
  });
  var keep = candidates.filter(function(c) { return !c.dominated; });

  // ─── Pass 3: hit testing ────────────────────────────────────
  // elementFromPoint already ignores pointer-events:none decorations. An
  // unrelated div that wins hit testing blocks input just like a button does;
  // its events do not bubble to a covered sibling. Keep partially exposed
  // targets if any sample is reachable, including same-origin frame/shadow UI.
  var visible = [];
  for (var i = 0; i < keep.length; i++) {
    var c = keep[i];
    var probes = [
      [c.x + c.w / 2, c.y + c.h / 2],
      [c.x + Math.max(2, Math.min(c.w - 2, c.w * 0.25)), c.y + c.h / 2],
      [c.x + Math.max(2, Math.min(c.w - 2, c.w * 0.75)), c.y + c.h / 2]
    ];
    var reachable = false;
    for (var p = 0; p < probes.length && !reachable; p++) {
      var px = probes[p][0], py = probes[p][1];
      if (px < 0 || py < 0 || px >= vw || py >= vh) continue;
      if (apReaches(c.el, apHit(px, py), true)) reachable = true;
    }
    if (reachable) visible.push(c);
  }

  // ─── Pass 4: rank, cap, label ────────────────────────────────
  // Score = priority × big-multiplier + log(area). Priority dominates
  // strictly; area is the tiebreaker so same-tier elements stay in
  // a sensible order (Publish button beats hidden secondary actions).
  function safetyPriority(c) {
    if (c.dangerous) return 3;
    if (c.loading) return 2;
    if (c.disabled) return 1;
    return 0;
  }
  function score(c) { return c.prio * 1e6 + Math.sqrt(c.w * c.h); }
  var safety = visible.filter(function(c) { return safetyPriority(c) > 0; });
  var ordinary = visible.filter(function(c) { return safetyPriority(c) === 0; });
  safety.sort(function(a, b) {
    var d = safetyPriority(b) - safetyPriority(a);
    return d || score(b) - score(a);
  });
  ordinary.sort(function(a, b) { return score(b) - score(a); });
  // Safety controls are never lost to the ordinary 50-target budget. If a
  // pathological page has >50 safety controls, retain them all.
  visible = safety.concat(ordinary.slice(0, Math.max(0, 50 - safety.length)));

  // Strip the el reference (not JSON-encodable + serializing DOM
  // nodes hangs chromedp.Evaluate) and assign final labels.
  var out = [];
  for (var k = 0; k < visible.length; k++) {
    var c = visible[k];
    somState.targets[c.id] = {element:c.el, x:c.x + c.w/2, y:c.y + c.h/2, name:c.accessible_name, role:c.role};
    out.push({
      id: c.id, x: c.x, y: c.y, w: c.w, h: c.h,
      tag: c.tag, role: c.role, text: c.text, accessible_name: c.accessible_name, type: c.type,
      placeholder: c.placeholder, current_value: c.current_value, pattern: c.pattern,
      format_hint: c.format_hint, date_like: c.date_like, validity: c.validity,
      checked: c.checked, indeterminate: c.indeterminate,
      disabled: c.disabled, loading: c.loading, target_loading: c.target_loading,
      container_loading: c.container_loading, page_loading_indicators: c.page_loading_indicators,
      dangerous: c.dangerous, effect: c.effect, destructive_effect: c.destructive_effect,
      label: k + 1
    });
  }
  return out;
})()
`

// Color by element family. Matches the tool-def description so the
// agent knows what each color means. Colors chosen for contrast
// against typical page backgrounds and readability in JPEG q60.
var (
	colorLink   = color.RGBA{R: 59, G: 130, B: 246, A: 255}  // blue  — <a>
	colorButton = color.RGBA{R: 34, G: 197, B: 94, A: 255}   // green — <button>, [role=button]
	colorInput  = color.RGBA{R: 249, G: 115, B: 22, A: 255}  // orange — <input>, <textarea>, <select>
	colorOther  = color.RGBA{R: 107, G: 114, B: 128, A: 255} // gray  — generic [onclick] / [tabindex]
	colorBorder = color.RGBA{R: 255, G: 255, B: 255, A: 255} // white badge border for contrast
	colorText   = color.White
)

func ColorFor(e Element) color.RGBA {
	switch e.Tag {
	case "a":
		return colorLink
	case "button":
		return colorButton
	case "input", "textarea", "select":
		return colorInput
	}
	if e.Role == "button" || e.Role == "switch" || e.Role == "checkbox" || e.Role == "radio" {
		return colorButton
	}
	if e.Role == "link" {
		return colorLink
	}
	if e.Role == "combobox" || e.Role == "option" {
		return colorInput
	}
	return colorOther
}

// Annotate composites SoM badges onto a raw screenshot. Accepts JPEG
// or PNG; returns the same format, same dimensions. Badges are small
// filled rects at each element's top-left corner with the label
// number in white. If APTEVA_COMPUTER_SOM_BOX is set, a 1-px outline is also
// drawn around each element's full bbox (helps the model associate
// label with region, at the cost of visual noise).
func Annotate(raw []byte, elements []Element) ([]byte, error) {
	src, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("som: decode: %w", err)
	}
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)

	drawBox := os.Getenv("APTEVA_COMPUTER_SOM_BOX") != ""

	for _, e := range elements {
		col := ColorFor(e)
		drawBadge(dst, e, col)
		if drawBox {
			drawOutline(dst, e, col)
		}
	}

	var out bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&out, dst)
	default:
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 75})
	}
	if err != nil {
		return nil, fmt.Errorf("som: encode: %w", err)
	}
	return out.Bytes(), nil
}

// drawBadge paints one numeric badge at element (e.X, e.Y). Badge
// size depends on label digit count so two-digit labels stay readable.
// If the badge would fall off the viewport's top/left, it's nudged
// inward so it stays visible.
func drawBadge(dst *image.RGBA, e Element, col color.RGBA) {
	label := strconv.Itoa(e.Label)
	// 7x13 basic font. Badge = label_width + 8 horizontal padding,
	// 16 tall. One or two digits fits 14+8=22 or 7+8=15 wide.
	bw := len(label)*7 + 8
	bh := 16
	bx, by := e.X, e.Y
	// Nudge to stay inside the destination.
	if bx < 0 {
		bx = 0
	}
	if by < 0 {
		by = 0
	}
	maxX := dst.Bounds().Dx()
	maxY := dst.Bounds().Dy()
	if bx+bw > maxX {
		bx = maxX - bw
	}
	if by+bh > maxY {
		by = maxY - bh
	}

	// White 1-px border for contrast against any background.
	border := image.Rect(bx-1, by-1, bx+bw+1, by+bh+1)
	draw.Draw(dst, border, &image.Uniform{colorBorder}, image.Point{}, draw.Src)
	// Filled rect.
	fill := image.Rect(bx, by, bx+bw, by+bh)
	draw.Draw(dst, fill, &image.Uniform{col}, image.Point{}, draw.Src)
	// Label text, white, centered.
	face := basicfont.Face7x13
	tx := bx + (bw-len(label)*7)/2
	ty := by + 12 // baseline for 13-px font in 16-px box
	(&font.Drawer{
		Dst:  dst,
		Src:  &image.Uniform{colorText},
		Face: face,
		Dot:  fixed.P(tx, ty),
	}).DrawString(label)
}

// drawOutline strokes a 1-px rectangle around the element's full bbox.
// Helps the model associate label with region. Opt-in via APTEVA_COMPUTER_SOM_BOX.
func drawOutline(dst *image.RGBA, e Element, col color.RGBA) {
	x0, y0 := e.X, e.Y
	x1, y1 := e.X+e.W, e.Y+e.H
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > dst.Bounds().Dx() {
		x1 = dst.Bounds().Dx()
	}
	if y1 > dst.Bounds().Dy() {
		y1 = dst.Bounds().Dy()
	}
	// Top + bottom lines
	draw.Draw(dst, image.Rect(x0, y0, x1, y0+1), &image.Uniform{col}, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(x0, y1-1, x1, y1), &image.Uniform{col}, image.Point{}, draw.Src)
	// Left + right lines
	draw.Draw(dst, image.Rect(x0, y0, x0+1, y1), &image.Uniform{col}, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(x1-1, y0, x1, y1), &image.Uniform{col}, image.Point{}, draw.Src)
}

// UnmarshalElements parses the JSON array returned by EnumScript.
// Separate from Evaluate-call site so we can unit-test it.
func UnmarshalElements(data []byte) ([]Element, error) {
	var els []Element
	if err := json.Unmarshal(data, &els); err != nil {
		return nil, err
	}
	return els, nil
}

// Enabled is the app-level SoM gate. The Computer app always annotates
// screenshots so every agent sees the same label-first interaction surface.
func Enabled() bool {
	return true
}
