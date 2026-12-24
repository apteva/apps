// Package clickguard validates the live DOM target immediately before a real
// CDP mouse event. It prevents stale-label clicks, clicks on loading/disabled
// controls, and unconfirmed raw-coordinate clicks on consequential actions.
package clickguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/apteva/apps/mcp/computer/internal/browser/cdputil"
	"strings"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/hittest"
	"github.com/chromedp/cdproto/input"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

type Options struct {
	WorkflowConstraints        []computer.WorkflowConstraint
	TargetID                   string
	ExpectedText               string
	ExpectedEffect             string
	ConfirmConsequence         string
	EnforceConsequence         bool
	RequireExpectedIfDangerous bool
}

// ConsequenceError is returned before mouse dispatch when the caller's intent
// and explicit acknowledgement do not match the live target's consequence.
// Callers can use errors.As to return a structured, retry-safe rejection.
type ConsequenceError struct {
	WorkflowID         string
	AllowedEffect      string
	ScheduledAt        string
	Code               string
	Target             Target
	DetectedEffect     string
	ExpectedEffect     string
	ConfirmConsequence string
}

func (e *ConsequenceError) Error() string {
	if e == nil {
		return "click rejected: consequence guard failed"
	}
	actual := strings.TrimSpace(e.Target.AccessibleName)
	if actual == "" {
		actual = strings.TrimSpace(e.Target.Text)
	}
	switch e.Code {
	case "workflow_effect_mismatch", "workflow_resource_mismatch", "workflow_schedule_mismatch", "workflow_schedule_unverifiable", "workflow_target_unverifiable":
		return fmt.Sprintf("click rejected: %s: operator workflow %q permits only %s for its registered resource at %s; no action was executed. Do not change confirmation arguments to bypass this constraint; use the authorized schedule or ask the operator to revise it", e.Code, e.WorkflowID, e.AllowedEffect, e.ScheduledAt)
	case "semantic_intent_mismatch":
		return fmt.Sprintf("click rejected: semantic_intent_mismatch: requested effect %q but live target %s is classified as %q; no action was executed", e.ExpectedEffect, describe(e.Target, actual), e.DetectedEffect)
	default:
		return fmt.Sprintf("click rejected: consequence_confirmation_required: live target %s is classified as %q; no action was executed. Check the authorized task before choosing a target; acknowledging a detected effect does not authorize it", describe(e.Target, actual), e.DetectedEffect)
	}
}

type Target struct {
	WorkflowObservations []WorkflowObservation `json:"workflow_observations,omitempty"`
	ID                   string                `json:"id,omitempty"`
	X                    int                   `json:"x,omitempty"`
	Y                    int                   `json:"y,omitempty"`
	Tag                  string                `json:"tag"`
	Role                 string                `json:"role,omitempty"`
	Text                 string                `json:"text,omitempty"`
	AccessibleName       string                `json:"accessible_name,omitempty"`
	Disabled             bool                  `json:"disabled"`
	Loading              bool                  `json:"loading"`
	TargetLoading        bool                  `json:"target_loading"`
	ContainerLoading     bool                  `json:"container_loading"`
	PageLoadingCount     int                   `json:"page_loading_indicators"`
	Stale                bool                  `json:"stale,omitempty"`
	Dangerous            bool                  `json:"dangerous"`
	Effect               string                `json:"effect,omitempty"`
	DestructiveEffect    string                `json:"destructive_effect,omitempty"`
	OpaqueFrame          bool                  `json:"opaque_frame,omitempty"`
	// Scrolled means the element had no reachable point where it was, so it was
	// scrolled into view and must be measured again once layout settles.
	Scrolled bool `json:"scrolled,omitempty"`
	// Obstructed means input at every sampled point goes to another element.
	Obstructed bool   `json:"obstructed,omitempty"`
	CoveredBy  string `json:"covered_by,omitempty"`
}

// Click performs validation and mouse dispatch inside one chromedp action.
// No page task or screenshot can run between the live hit-test and dispatch.
func Click(ctx context.Context, x, y, clickCount int, options Options) (Target, error) {
	if clickCount <= 0 {
		clickCount = 1
	}
	var target Target
	attempted := false
	err := cdputil.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		inspect := func(mayScroll bool) error {
			target = Target{}
			result, exception, err := cdpruntime.Evaluate(inspectWorkflowScript(inspectScript(x, y, options.TargetID, mayScroll), options.WorkflowConstraints)).WithReturnByValue(true).Do(ctx)
			if err != nil {
				return fmt.Errorf("inspect click target: %w", err)
			}
			if exception != nil {
				return fmt.Errorf("inspect click target: %s", exception.Text)
			}
			if result == nil || len(result.Value) == 0 {
				return errors.New("click target inspection returned no result")
			}
			if err := json.Unmarshal(result.Value, &target); err != nil {
				return fmt.Errorf("decode click target: %w", err)
			}
			return nil
		}
		if err := inspect(true); err != nil {
			return err
		}
		if target.Scrolled {
			if err := chromedp.Sleep(50 * time.Millisecond).Do(ctx); err != nil {
				return err
			}
			if err := inspect(false); err != nil {
				return err
			}
		}
		if err := Validate(target, options); err != nil {
			return err
		}
		dispatchX, dispatchY := x, y
		if options.TargetID != "" {
			dispatchX, dispatchY = target.X, target.Y
		}
		button := input.Left
		attempted = true
		if err := input.DispatchMouseEvent(input.MousePressed, float64(dispatchX), float64(dispatchY)).
			WithButton(button).WithClickCount(int64(clickCount)).Do(ctx); err != nil {
			return err
		}
		return input.DispatchMouseEvent(input.MouseReleased, float64(dispatchX), float64(dispatchY)).
			WithButton(button).WithClickCount(int64(clickCount)).Do(ctx)
	}))
	if !attempted {
		err = computer.BeforeInput(err)
	}
	return target, err
}

// FocusAfterClick focuses the clicked element when the click left focus on the
// page body, which headless Chrome sometimes does for form fields. Focus the
// page itself moved is left alone: taking it back would fire blur on, and so
// close, a popup or search box the click just opened.
func FocusAfterClick(ctx context.Context, target Target) string {
	var tag string
	_ = cdputil.Run(ctx, chromedp.Evaluate(fmt.Sprintf(`(function(){%s
  var active=document.activeElement;
  if(active&&active!==document.body&&active!==document.documentElement)return '';
  var el=apHit(%d,%d);
  if(!el||typeof el.focus!=='function')return '';
  el.focus();
  return el.ownerDocument.activeElement===el?el.tagName:'';
})()`, hittest.Script, target.X, target.Y), &tag))
	return strings.ToLower(tag)
}

func Validate(target Target, options Options) error {
	actual := strings.TrimSpace(target.AccessibleName)
	if actual == "" {
		actual = strings.TrimSpace(target.Text)
	}
	if target.Stale {
		return fmt.Errorf("click rejected: stale_target: target_id %q no longer identifies the same live DOM element; take a fresh semantic screenshot", options.TargetID)
	}
	if target.TargetLoading || target.Loading {
		return fmt.Errorf("click rejected: target %s is loading; wait for a stable screenshot", describe(target, actual))
	}
	if target.Disabled {
		return fmt.Errorf("click rejected: target %s is disabled", describe(target, actual))
	}
	if target.Obstructed {
		if target.CoveredBy == "" {
			return fmt.Errorf("click rejected: target %s has no visible point to click; no action was executed. Take a fresh screenshot", describe(target, actual))
		}
		return fmt.Errorf("click rejected: target %s is covered by %s; no action was executed. Close or move what covers it, then take a fresh screenshot", describe(target, actual), target.CoveredBy)
	}
	if err := validateWorkflow(target, options); err != nil {
		return err
	}
	expected := normalize(options.ExpectedText)
	if target.OpaqueFrame {
		if options.RequireExpectedIfDangerous {
			return fmt.Errorf("click rejected: raw coordinate lands inside a cross-origin frame whose live semantics cannot be verified; use a current Set-of-Mark label")
		}
		// A label carries the current cross-frame AX/SoM target. Browser script
		// isolation prevents inspecting that element from the top frame, so keep
		// existing label behavior instead of falsely reporting a name mismatch.
		return nil
	}
	if options.RequireExpectedIfDangerous && target.Dangerous && expected == "" {
		return fmt.Errorf("click rejected: raw coordinate resolves to consequential target %s (%s); pass expected_text with its exact accessible name", describe(target, actual), target.DestructiveEffect)
	}
	if expected != "" && normalize(actual) != expected {
		return fmt.Errorf("click rejected: expected target %q but live target is %s", strings.TrimSpace(options.ExpectedText), describe(target, actual))
	}
	if options.EnforceConsequence {
		detected := CanonicalEffect(target.DestructiveEffect)
		expectedEffect := CanonicalEffect(options.ExpectedEffect)
		confirmation := CanonicalEffect(options.ConfirmConsequence)
		if target.Dangerous || detected != "" {
			if expectedEffect != "" && expectedEffect != detected {
				return &ConsequenceError{Code: "semantic_intent_mismatch", Target: target, DetectedEffect: detected, ExpectedEffect: expectedEffect, ConfirmConsequence: confirmation}
			}
			if expectedEffect == "" || confirmation != detected {
				return &ConsequenceError{Code: "consequence_confirmation_required", Target: target, DetectedEffect: detected, ExpectedEffect: expectedEffect, ConfirmConsequence: confirmation}
			}
		}
	}
	return nil
}

// CanonicalEffect maps the established SoM risk codes to the smaller public
// consequence vocabulary. Unknown values are normalized but preserved so a
// future detector fails closed instead of silently becoming safe.
func CanonicalEffect(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch normalized {
	case "immediate_publish", "immediate_external_commit":
		return "immediate_external_commit"
	case "schedule_publish", "scheduled_external_commit":
		return "scheduled_external_commit"
	case "immediate_send", "message_send":
		return "message_send"
	case "destructive_delete", "delete":
		return "delete"
	case "financial_action", "permission_change", "account_change":
		return normalized
	case "navigation_only", "open_configuration", "save_draft", "none", "":
		return normalized
	default:
		return normalized
	}
}

func IsConsequentialEffect(effect string) bool {
	switch CanonicalEffect(effect) {
	case "immediate_external_commit", "scheduled_external_commit", "message_send", "financial_action", "delete", "permission_change", "account_change":
		return true
	default:
		return false
	}
}

// StoreResult copies the atomic live-target observation into the action's
// optional result sink. It is intentionally tiny so every CDP backend shares
// identical consequence reporting without another DOM inspection.
func StoreResult(result *computer.ClickResult, target Target, options Options, dispatched bool) {
	if result == nil {
		return
	}
	name := strings.TrimSpace(target.AccessibleName)
	if name == "" {
		name = strings.TrimSpace(target.Text)
	}
	detected := CanonicalEffect(target.DestructiveEffect)
	*result = computer.ClickResult{
		TargetName:       name,
		TargetRole:       target.Role,
		DetectedEffect:   detected,
		LegacyEffect:     target.DestructiveEffect,
		Dangerous:        target.Dangerous || detected != "",
		Confirmed:        detected != "" && CanonicalEffect(options.ExpectedEffect) == detected && CanonicalEffect(options.ConfirmConsequence) == detected,
		ActionDispatched: dispatched,
	}
}

func normalize(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

func describe(target Target, name string) string {
	if name != "" {
		return fmt.Sprintf("%q", name)
	}
	if target.Role != "" {
		return fmt.Sprintf("<%s role=%s> without an accessible name", target.Tag, target.Role)
	}
	return fmt.Sprintf("<%s> without an accessible name", target.Tag)
}

func inspectScript(x, y int, targetID string, mayScroll bool) string {
	targetJSON, _ := json.Marshal(targetID)
	return fmt.Sprintf(`(function(){
%s
  var opaqueFrame=false;
  var requestedID=%s, saved=null;
  if(requestedID){
    var state=window.__aptevaComputerSOM;
    saved=state&&state.targets&&state.targets[requestedID];
    if(!saved||!saved.element||!saved.element.isConnected||!apFrameOffset(saved.element))return {id:requestedID,tag:'unknown',stale:true,disabled:false,loading:false,target_loading:false,dangerous:false};
  }
  var leaf = saved?saved.element:apHit(%d, %d);
  if (!saved && leaf && leaf.tagName==='IFRAME') { try { opaqueFrame=!leaf.contentDocument; } catch (e) { opaqueFrame=true; } }
  if (!leaf) return {tag:'unknown',disabled:false,loading:false,dangerous:false};
  var interactive = 'button,a[href],input,select,textarea,[role="button"],[role="link"],[role="menuitem"],[role="tab"],[role="checkbox"],[role="radio"],[role="switch"],[role="gridcell"],[onclick],[tabindex]:not([tabindex="-1"])';
  function interactiveAncestor(node) {
    for (var current=node; current;) {
      if (current.matches && current.matches(interactive)) return current;
      if (current.parentElement) { current=current.parentElement; continue; }
      var root=current.getRootNode&&current.getRootNode();
      current=root&&root.host ? root.host : null;
    }
    return node;
  }
  var el = saved?saved.element:interactiveAncestor(leaf);
  function clean(v){ return String(v || '').replace(/\s+/g,' ').trim(); }
  function labelledBy(node){
    var ids = clean(node.getAttribute && node.getAttribute('aria-labelledby'));
    if (!ids) return '';
    var doc=node.ownerDocument||document;
    return clean(ids.split(/\s+/).map(function(id){var n=doc.getElementById(id);return n?(n.innerText||n.textContent||''):'';}).join(' '));
  }
  function associatedLabel(node){
    if(!node)return '';
    var doc=node.ownerDocument||document;
    if(node.id){
      try{var lab=doc.querySelector('label[for="'+CSS.escape(node.id)+'"]');if(lab)return clean(lab.innerText||lab.textContent);}
      catch(e){}
    }
    var closest=node.closest&&node.closest('label');
    return closest?clean(closest.innerText||closest.textContent):'';
  }
  function adjacentRowLabel(node){
    if(!node||!node.matches||!node.matches('input[type="checkbox"],input[type="radio"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]'))return '';
    var selector='input[type="checkbox"],input[type="radio"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]';
    for(var row=node.parentElement,depth=0;row&&depth<5;row=row.parentElement,depth++){
      var rect=row.getBoundingClientRect();if(rect.height>140||rect.width>Math.min(window.innerWidth,1200))break;
      var controls=row.querySelectorAll(selector),label=clean(row.innerText||row.textContent||'');
      if(controls.length===1&&controls[0]===node&&label&&label.length<=180)return label;
    }
    return '';
  }
  function name(node){
    var result=clean((node.getAttribute && node.getAttribute('aria-label')) || labelledBy(node) ||
      associatedLabel(node) || adjacentRowLabel(node) || (node.getAttribute && node.getAttribute('title')) || node.innerText || node.textContent ||
      node.value || (node.getAttribute && node.getAttribute('alt')) ||
      (node.getAttribute && node.getAttribute('aria-placeholder')) ||
      (node.getAttribute && node.getAttribute('placeholder')) ||
      (node.getAttribute && node.getAttribute('data-placeholder')) ||
      (node.getAttribute && node.getAttribute('data-text')) || '');
    if (!result && (node.isContentEditable || (node.getAttribute&&node.getAttribute('role')==='textbox'))) {
      try {
        var view=node.ownerDocument&&node.ownerDocument.defaultView,pseudo=(view||window).getComputedStyle(node,'::before'),content=pseudo&&pseudo.content;
        if (content&&content!=='none'&&content!=='normal'&&content!=='""'&&content!=="''"&&!/^attr\(.+\)$/.test(content)) {
          result=clean(/^['"][\s\S]*['"]$/.test(content)?content.slice(1,-1):content);
        }
      } catch(e) {}
    }
    return result;
  }
  function visible(node){
    if (!node || !node.getBoundingClientRect) return false;
    var r=node.getBoundingClientRect(),view=node.ownerDocument&&node.ownerDocument.defaultView;
    if(r.width<2||r.height<2)return false;
    try{if(node.checkVisibility&&!node.checkVisibility({checkOpacity:true,checkVisibilityCSS:true}))return false;}catch(e){}
    for(var n=node;n&&n.nodeType===1;n=n.parentElement){var s=(view||window).getComputedStyle(n);if(s.display==='none'||s.visibility==='hidden'||parseFloat(s.opacity||'1')<0.1)return false;}
    return true;
  }
  function loadingMarker(n){
    if(!n||!n.getAttribute)return false;
    if(n.getAttribute('aria-busy')==='true'||n.getAttribute('data-loading')==='true'||n.getAttribute('data-state')==='loading')return true;
    return /(^|[-_\s])(loading|is-loading|pending)([-_\s]|$)/.test(clean(n.className).toLowerCase());
  }
  function targetLoading(node){
    if(loadingMarker(node))return true;
    var indicators=node.querySelectorAll?node.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"]'):[];
    for(var i=0;i<indicators.length;i++) if(visible(indicators[i])) return true;
    var selector='button,input,select,textarea,[role="button"],[role="checkbox"],[role="radio"],[role="switch"],[aria-checked]';
    for(var row=node.parentElement,depth=0;row&&depth<3;row=row.parentElement,depth++){var rect=row.getBoundingClientRect();if(rect.height>140||rect.width>Math.min(window.innerWidth,1200))break;var controls=row.querySelectorAll(selector);if(controls.length!==1||controls[0]!==node)continue;if(loadingMarker(row))return true;var rowIndicators=row.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"]');for(var j=0;j<rowIndicators.length;j++)if(visible(rowIndicators[j]))return true;break;}
    return false;
  }
  function containerLoading(node){for(var n=node&&node.parentElement;n&&n!==n.ownerDocument.documentElement;n=n.parentElement)if(loadingMarker(n))return true;return false;}
  function pageLoadingCount(){var nodes=document.querySelectorAll('[role="progressbar"],[aria-label*="loading" i],[aria-label*="saving" i],[class*="spinner" i],[data-loading="true"],[aria-busy="true"]'),count=0;for(var i=0;i<nodes.length;i++)if(visible(nodes[i]))count++;return count;}
  var disabled=!!(el.disabled||(el.matches&&el.matches(':disabled'))||(el.getAttribute&&el.getAttribute('aria-disabled')==='true')||(el.closest&&el.closest('[inert]')));
  var accessible=name(el), text=clean(el.innerText||el.textContent||'');
  var semantic=clean(accessible).toLowerCase(), effect='';
  if(/^(create|new|edit|view|open)\s+(a\s+)?post\b/.test(semantic)||/^(publish|schedule)\s+(date|time)\b/.test(semantic))effect='';
  else if(/^(schedule|confirm schedule|schedule post|schedule publication|publish later)(\b|$)/.test(semantic))effect='schedule_publish';
  else if(/^(publish|publish now|post now)(\b|$)/.test(semantic))effect='immediate_publish';
  else if(/^(delete|destroy|erase|remove permanently)(\b|$)/.test(semantic))effect='destructive_delete';
  else if(/^(send|send now)(\b|$)/.test(semantic))effect='immediate_send';
  else if(/^(pay|payout|purchase|buy|checkout|place order|withdraw)(\b|$)/.test(semantic))effect='financial_action';
  else if(/^(grant access|revoke access|change permissions|make admin|remove admin)(\b|$)/.test(semantic))effect='permission_change';
  else if(/^(deactivate account|close account|transfer account)(\b|$)/.test(semantic))effect='account_change';
  var busy=targetLoading(el),dx=%d,dy=%d,obstructed=false,coveredBy='';
  // Label input goes to a point where the element itself is on top. A tall
  // element can have its centre outside the viewport, and an overlay opened
  // since the screenshot would otherwise receive the click.
  function reachablePoint(node){
    var o=apFrameOffset(node),blocker=null,ancestor=null;
    function sample(r){
      var left=Math.max(o.left,o.x+r.left),top=Math.max(o.top,o.y+r.top),right=Math.min(o.right,o.x+r.right),bottom=Math.min(o.bottom,o.y+r.bottom);
      if(right-left<1||bottom-top<1)return null;
      var steps=[0.5,0.25,0.75,0.05,0.95];
      for(var i=0;i<steps.length;i++)for(var j=0;j<steps.length;j++){
        var px=Math.min(Math.round(left+(right-left)*steps[j]),Math.ceil(right)-1),py=Math.min(Math.round(top+(bottom-top)*steps[i]),Math.ceil(bottom)-1),hit=apHit(px,py);
        if(apReaches(node,hit,false))return {x:px,y:py};
        if(!hit)continue;
        if(apReaches(node,hit,true)){if(!ancestor)ancestor={x:px,y:py};}
        else if(!blocker)blocker=hit;
      }
      return null;
    }
    // An inline link that wraps has a box covering text that is not the link.
    var lines=node.getClientRects(),found=null;
    for(var i=0;i<lines.length&&i<4&&!found;i++)found=sample(lines[i]);
    found=found||sample(node.getBoundingClientRect());
    // Landing on an ancestor is accepted only when nothing else is on top.
    return found||(!blocker&&ancestor)||{blocker:blocker};
  }
  if(saved){
    var point=reachablePoint(el);
    if(point.x===undefined&&%t&&el.scrollIntoView){
      try{el.scrollIntoView({behavior:'instant',block:'center',inline:'nearest'});return {id:requestedID,tag:'unknown',scrolled:true};}catch(e){}
    }
    if(point.x===undefined){
      obstructed=true;
      if(point.blocker){
        var b=interactiveAncestor(point.blocker),label=clean(name(b)).slice(0,80);
        coveredBy='<'+(b.tagName||'').toLowerCase()+(b.id?'#'+b.id:'')+(b.getAttribute('role')?' role='+b.getAttribute('role'):'')+'>'+(label?' "'+label+'"':'');
      }
    }else{dx=point.x;dy=point.y;}
  }
  var semanticEffect=effect;if(!semanticEffect){if(el.isContentEditable||((el.getAttribute&&el.getAttribute('role'))==='textbox'))semanticEffect='edit_draft';else if((el.getAttribute&&((el.getAttribute('aria-haspopup'))||(el.getAttribute('aria-controls'))))||/^(free access|paid access|more options|action menu)\b/.test(semantic))semanticEffect='open_configuration';else semanticEffect='navigation_only';}
  return {id:requestedID||'',x:dx,y:dy,tag:(el.tagName||'unknown').toLowerCase(),role:(el.getAttribute&&el.getAttribute('role'))||'',text:text.slice(0,120),accessible_name:accessible,disabled:disabled,loading:busy,target_loading:busy,container_loading:containerLoading(el),page_loading_indicators:pageLoadingCount(),obstructed:obstructed,covered_by:coveredBy,dangerous:effect!=='',effect:semanticEffect,destructive_effect:effect,opaque_frame:opaqueFrame};
})()`, hittest.Script, string(targetJSON), x, y, x, y, mayScroll)
}
