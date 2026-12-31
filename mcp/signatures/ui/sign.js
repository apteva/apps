// Signer-side enhancement for the Signatures signing page.
//
// Renders the PDF with pdf.js and overlays this recipient's field
// boxes at the exact positions the sender placed, so the signer sees
// where each signature/initial/date will land. Also upgrades signature
// inputs with a Type/Draw toggle; drawn signatures submit as a
// data:image/png payload in the same form field.
//
// The page works without this script (noscript iframe + plain form);
// everything here is progressive enhancement. All same-origin URLs
// must keep the page's query string (project_id) — the platform
// resolves the app install from it on anonymous requests.

const dataEl = document.getElementById("signing-data");
const doc = document.getElementById("doc");
if (dataEl && doc) {
  boot(JSON.parse(dataEl.textContent)).catch((err) => {
    console.error("signing page enhancement failed:", err);
    fallbackIframe();
  });
}

function pageQuery() {
  return new URL(import.meta.url).search || "";
}

function withTimeout(promise, ms, message) {
  return Promise.race([promise, new Promise((_, reject) => setTimeout(() => reject(new Error(message)), ms))]);
}

function fallbackIframe() {
  const payload = JSON.parse(dataEl.textContent);
  doc.innerHTML = "";
  const frame = document.createElement("iframe");
  frame.src = payload.doc_url;
  frame.title = "Document";
  frame.style.cssText = "width:100%;height:75vh;border:0;background:#fff";
  doc.appendChild(frame);
}

async function boot(payload) {
  const q = pageQuery();
  const pdfjs = await import(new URL("./pdf.min.mjs" + q, import.meta.url).href);
  pdfjs.GlobalWorkerOptions.workerSrc = new URL("./pdf.worker.min.mjs" + q, import.meta.url).href;

  const boxes = new Map(); // field id -> box element
  const inputs = new Map(); // field id -> {input, type}

  setupReview(pdfjs, inputs);

  // Wire the form first: the Type/Draw controls and live previews must
  // not wait on page rendering (a slow PDF should never block signing).
  for (const label of document.querySelectorAll("label[data-field-id]")) {
    const id = Number(label.dataset.fieldId);
    const type = label.dataset.fieldType;
    const input = label.querySelector("input");
    if (!input) continue;
    inputs.set(id, { input, type, label: label });
    if (type === "signature") enhanceSignature(id, label, input);
    input.addEventListener("input", () => paint(id));
    input.addEventListener("focus", () => highlight(id, true));
    input.addEventListener("blur", () => highlight(id, false));
  }

  const bytes = await fetch(payload.doc_url, { credentials: "same-origin" }).then((r) => {
    if (!r.ok) throw new Error("document fetch failed: " + r.status);
    return r.arrayBuffer();
  });
  const pdf = await pdfjs.getDocument({ data: bytes }).promise;

  doc.innerHTML = "";
  const fieldsByPage = new Map();
  for (const f of payload.fields || []) {
    if (!fieldsByPage.has(f.page)) fieldsByPage.set(f.page, []);
    fieldsByPage.get(f.page).push(f);
  }

  // clientWidth can legitimately be 0 here — background tabs and
  // embedded webviews may not have laid out yet — which once produced
  // a negative width, NaN canvas sizes, and a silently blank document.
  // Fall back through the window width and clamp to a sane range.
  const availWidth = (doc.clientWidth || window.innerWidth - 430 || 848) - 28;
  const cssWidth = Math.max(320, Math.min(availWidth, 900));

  for (let n = 1; n <= pdf.numPages; n++) {
    const page = await pdf.getPage(n);
    const wrap = document.createElement("div");
    wrap.className = "pdfpage";
    doc.appendChild(wrap);

    const base = page.getViewport({ scale: 1 });
    const scale = cssWidth / base.width;
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    const viewport = page.getViewport({ scale: scale * dpr });

    const canvas = document.createElement("canvas");
    canvas.width = Math.floor(viewport.width);
    canvas.height = Math.floor(viewport.height);
    wrap.style.width = cssWidth + "px";
    wrap.style.height = Math.floor(base.height * scale) + "px";
    wrap.appendChild(canvas);
    try {
      // intent "print" renders in one pass without requestAnimationFrame
      // chunking — rAF is throttled to a standstill in background tabs
      // and embedded webviews, which left multi-chunk pages hanging.
      await withTimeout(
        page.render({ canvasContext: canvas.getContext("2d"), viewport, intent: "print" }).promise,
        20000,
        "page " + n + " render timed out",
      );
    } catch (err) {
      console.error("signing page: page", n, "failed to render:", err);
      canvas.remove();
      const note = document.createElement("div");
      note.style.cssText = "display:flex;align-items:center;justify-content:center;height:100%;color:#94a3b8;font-size:13px";
      note.textContent = "Page " + n + " preview unavailable";
      wrap.appendChild(note);
    }

    for (const f of fieldsByPage.get(n) || []) {
      const box = document.createElement("div");
      box.className = "fieldbox";
      box.style.left = (f.x * 100).toFixed(3) + "%";
      box.style.top = (f.y * 100).toFixed(3) + "%";
      box.style.width = (f.width * 100).toFixed(3) + "%";
      box.style.height = (f.height * 100).toFixed(3) + "%";
      box.title = f.label + (f.required ? " (required)" : "");
      box.textContent = f.label;
      box.addEventListener("click", () => focusField(f));
      wrap.appendChild(box);
      boxes.set(f.id, box);
    }
    for (const f of fieldsByPage.get(n) || []) paint(f.id);
  }

  function focusField(f) {
    const entry = inputs.get(f.id);
    if (!entry) return;
    entry.label.scrollIntoView({ behavior: "smooth", block: "center" });
    if (entry.type === "checkbox") {
      entry.input.checked = !entry.input.checked;
      paint(f.id);
    } else if (!entry.input.disabled && entry.input.type !== "hidden") {
      entry.input.focus({ preventScroll: true });
    }
  }

  function highlight(id, on) {
    const box = boxes.get(id);
    if (box) box.classList.toggle("focus", on);
    if (on) box && box.scrollIntoView({ behavior: "smooth", block: "center" });
  }

  function paint(id) {
    const box = boxes.get(id);
    const entry = inputs.get(id);
    if (!box || !entry) return;
    const f = (payload.fields || []).find((x) => x.id === id);
    box.innerHTML = "";
    let done = false;
    if (entry.type === "checkbox") {
      done = entry.input.checked;
      box.textContent = done ? "✓ " + f.label : f.label;
    } else if (entry.type === "date_signed") {
      box.textContent = new Date().toISOString().slice(0, 10) + " (auto)";
      done = true;
    } else if (entry.input.value.startsWith("data:image/")) {
      const img = document.createElement("img");
      img.src = entry.input.value;
      img.alt = f.label;
      box.appendChild(img);
      done = true;
    } else if (entry.input.value.trim()) {
      const span = document.createElement("span");
      span.className = entry.type === "signature" ? "sigtext" : "";
      span.textContent = entry.input.value;
      box.appendChild(span);
      if (entry.type === "signature") {
        document.fonts.load("24px Signature").then(() => {
          if (!span.isConnected) return;
          const factor = Math.min(box.clientWidth / span.scrollWidth, box.clientHeight / span.scrollHeight, 1);
          span.style.transform = "scale(" + factor + ")";
        });
      }
      done = true;
    } else {
      box.textContent = f.label;
    }
    box.classList.toggle("done", done);
  }

  function enhanceSignature(id, label, input) {
    const f = (payload.fields || []).find((x) => x.id === id);
    const aspect = f && f.height > 0 ? f.width / f.height : 4;

    const tabs = document.createElement("div");
    tabs.className = "sigtabs";
    const typeBtn = document.createElement("button");
    typeBtn.type = "button";
    typeBtn.textContent = "Type";
    typeBtn.className = "on";
    const drawBtn = document.createElement("button");
    drawBtn.type = "button";
    drawBtn.textContent = "Draw";
    tabs.append(typeBtn, drawBtn);

    const pad = document.createElement("canvas");
    pad.className = "sigpad";
    pad.style.display = "none";
    const padRow = document.createElement("div");
    padRow.className = "sigpadrow";
    padRow.style.display = "none";
    const hint = document.createElement("span");
    hint.className = "hint";
    hint.textContent = "Draw your signature above";
    const clearBtn = document.createElement("button");
    clearBtn.type = "button";
    clearBtn.textContent = "Clear";
    padRow.append(hint, clearBtn);

    // The whole control must live OUTSIDE the <label>: a label forwards
    // clicks to its first labelable descendant, and with buttons inside
    // that descendant became the Type button — so tapping Draw (or the
    // pad itself) immediately snapped the control back to Type.
    const wrap = document.createElement("div");
    label.insertAdjacentElement("afterend", wrap);
    wrap.append(tabs, input, pad, padRow);

    const ctx = pad.getContext("2d");
    let drawing = false;
    let drew = false;
    let typedValue = "";

    function sizePad() {
      const w = Math.max(pad.parentElement.clientWidth - 2, 260);
      const h = Math.round(w / Math.max(aspect, 1.5));
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      pad.style.height = h + "px";
      pad.width = Math.floor(w * dpr);
      pad.height = Math.floor(h * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.lineWidth = 2.4;
      ctx.lineCap = "round";
      ctx.lineJoin = "round";
      ctx.strokeStyle = "#172033";
      drew = false;
    }

    function pos(e) {
      const r = pad.getBoundingClientRect();
      return [e.clientX - r.left, e.clientY - r.top];
    }
    pad.addEventListener("pointerdown", (e) => {
      e.preventDefault();
      pad.setPointerCapture(e.pointerId);
      drawing = true;
      const [x, y] = pos(e);
      ctx.beginPath();
      ctx.moveTo(x, y);
    });
    pad.addEventListener("pointermove", (e) => {
      if (!drawing) return;
      const [x, y] = pos(e);
      drew = true;
      ctx.lineTo(x, y);
      ctx.stroke();
    });
    const stop = () => {
      if (!drawing) return;
      drawing = false;
      if (drew) {
        input.value = pad.toDataURL("image/png");
        paint(id);
      }
    };
    pad.addEventListener("pointerup", stop);
    pad.addEventListener("pointercancel", stop);
    clearBtn.addEventListener("click", () => {
      ctx.clearRect(0, 0, pad.width, pad.height);
      drew = false;
      input.value = "";
      paint(id);
    });

    typeBtn.addEventListener("click", () => {
      if (input.type === "text") return;
      typeBtn.className = "on";
      drawBtn.className = "";
      pad.style.display = "none";
      padRow.style.display = "none";
      input.type = "text";
      input.value = typedValue;
      paint(id);
    });
    drawBtn.addEventListener("click", () => {
      if (input.type === "hidden") return;
      drawBtn.className = "on";
      typeBtn.className = "";
      if (input.type !== "hidden") typedValue = input.value;
      input.type = "hidden";
      input.value = "";
      pad.style.display = "block";
      padRow.style.display = "flex";
      sizePad();
      paint(id);
    });
  }
}

// Render the server's actual PDF, one page at a time to bound memory on
// long agreements. The user can return to the same inputs without losing ink.
function setupReview(pdfjs, inputs) {
  const byId = (id) => document.getElementById(id);
  const form = byId("signform");
  const dialog = byId("review-dialog");
  const review = byId("review");
  const confirm = byId("confirm");
  const error = byId("review-error");
  const canvas = dialog.querySelector("canvas");
  const prev = byId("prev");
  const next = byId("next");
  const reviewId = document.createElement("input");
  reviewId.type = "hidden";
  reviewId.name = "review_id";
  form.append(reviewId);
  let pdf, current, generation = 0;
  function failed(err) {
    leaveReview();
    error.textContent = err.message || "Preview failed. Please try again.";
    review.disabled = false;
  }
  async function showPage(n) {
    const run = generation;
    prev.disabled = next.disabled = confirm.disabled = true;
    byId("page-number").textContent = "Loading…";
    try {
      const page = await pdf.getPage(n);
      if (run !== generation) return;
      const base = page.getViewport({ scale: 1 });
      const scale = Math.min(1700 / base.width, 2600 / base.height);
      const viewport = page.getViewport({ scale });
      canvas.width = Math.ceil(viewport.width);
      canvas.height = Math.ceil(viewport.height);
      await page.render({ canvasContext: canvas.getContext("2d"), viewport, intent: "print" }).promise;
      if (run !== generation) return;
      current = n;
      byId("page-number").textContent = n + " / " + pdf.numPages;
      canvas.parentElement.scrollTop = 0;
      prev.disabled = n === 1;
      next.disabled = n === pdf.numPages;
      confirm.disabled = false;
    } catch (err) {
      if (run === generation) failed(err);
    }
  }
  prev.onclick = () => showPage(current - 1);
  next.onclick = () => showPage(current + 1);
  byId("edit").onclick = leaveReview;
  dialog.oncancel = (e) => { e.preventDefault(); leaveReview(); };
  function leaveReview() {
    dialog.close();
    review.disabled = false;
    generation++;
    pdf?.destroy();
    pdf = null;
    canvas.width = 0;
  }
  confirm.onclick = () => {
    if (!form.reportValidity()) return leaveReview();
    confirm.disabled = true;
    form.submit();
  };
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (review.disabled || !form.reportValidity()) return;
    for (const { input, type } of inputs.values()) {
      if (type === "signature" && input.type === "hidden" && !input.value) {
        error.textContent = "Draw your signature or switch to Type.";
        return;
      }
    }
    review.disabled = true;
    reviewId.value = "";
    error.textContent = "Preparing review…";
    try {
      const response = await fetch(review.formAction, {
        method: "POST", body: new FormData(form), credentials: "same-origin",
      });
      if (!response.ok) throw new Error((await response.text()).slice(0, 300));
      reviewId.value = response.headers.get("X-Review-ID") || "";
      if (!reviewId.value) throw new Error("Missing review ID. Reload and try again.");
      pdf = await pdfjs.getDocument({ data: await response.arrayBuffer() }).promise;
      error.textContent = "";
      dialog.showModal();
      await showPage(1);
    } catch (err) { failed(err); }
  });
}
