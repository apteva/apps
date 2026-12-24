// Package hittest holds the DOM helpers that decide which element real mouse
// input reaches. Set-of-Mark labelling and the click guard share them so a
// target that receives a label is judged by the same rule when it is clicked.
package hittest

// Script declares, for use inside an injected function scope:
//
//	apParent(node)        parent in the rendered tree: slot, shadow host, frame
//	apContains(a, b)      containment across shadow roots and same-origin frames
//	apFrameOffset(el)     top-viewport offset and clip of the element's frame;
//	                      null when the document is detached
//	apHit(x, y)           deepest element at a top-viewport point
//	apReaches(el, top, ancestors)
//	                      whether input that lands on top activates el
const Script = `
  function apParent(n) {
    if (n.assignedSlot) return n.assignedSlot;
    if (n.parentNode) return n.parentNode;
    if (n.nodeType === 11) return n.host || null;
    if (n.nodeType === 9) { try { return n.defaultView && n.defaultView.frameElement; } catch (e) {} }
    return null;
  }
  function apContains(a, b) {
    for (var n = b; n; n = apParent(n)) if (n === a) return true;
    return false;
  }
  function apFrameOffset(el) {
    var o = {x: 0, y: 0, left: 0, top: 0, right: window.innerWidth, bottom: window.innerHeight};
    var chain = [], view = el.ownerDocument && el.ownerDocument.defaultView;
    try {
      for (; view && view !== window; view = view.parent) {
        if (!view.frameElement) return null;
        chain.unshift(view.frameElement);
      }
    } catch (e) { return null; }
    if (!view) return null;
    chain.forEach(function(frame) {
      var r = frame.getBoundingClientRect();
      o.x += r.left + frame.clientLeft; o.y += r.top + frame.clientTop;
      o.left = Math.max(o.left, o.x); o.top = Math.max(o.top, o.y);
      o.right = Math.min(o.right, o.x + frame.clientWidth); o.bottom = Math.min(o.bottom, o.y + frame.clientHeight);
    });
    return o;
  }
  function apHit(x, y) {
    var root = document, found = null;
    for (var depth = 0; root && depth < 24; depth++) {
      var top = root.elementFromPoint(x, y);
      if (!top || top === found) break;
      found = top;
      if (top.shadowRoot) { root = top.shadowRoot; continue; }
      if (top.tagName !== 'IFRAME') break;
      try {
        root = top.contentDocument;
        var r = top.getBoundingClientRect();
        x -= r.left + top.clientLeft; y -= r.top + top.clientTop;
      } catch (e) { break; }
    }
    return found;
  }
  function apReaches(el, top, ancestors) {
    if (!top) return false;
    if (apContains(el, top)) return true;
    for (var n = top; n; n = apParent(n)) if (n.tagName === 'LABEL' && n.control === el) return true;
    return !!ancestors && top.ownerDocument === el.ownerDocument && apContains(top, el);
  }
`
