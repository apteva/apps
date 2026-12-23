import { useCallback, useEffect, useState } from "react";

// Outside numbers: telephones and SIP addresses outside the project that a
// call can be forwarded to — as a flow step, in a ring group, after a wait in
// a queue or as a transfer target. This module edits each number's forwarding
// options and the project's forwarding rules.

export interface ForwardOptions {
  caller_audio?: "music" | "ringing" | "silence";
  accept_key?: boolean;
  announcement?: string;
  caller_id?: "company" | "caller";
  concurrent_call_limit?: number;
  max_duration_sec?: number;
}
export interface OutsideDestination { id: string; name: string; kind: string; enabled: boolean; config: Record<string, unknown> }
export interface ForwardRules {
  allowed_country_codes: string[]; block_premium: boolean; effective_country_codes: string[];
  /** Countries ordinary outbound calls may reach; empty means any. Absent on a server without this rule. */
  dial_country_codes?: string[];
}
export interface RulesForm { anyCountry: boolean; codes: string; blockPremium: boolean; dialCodes?: string }
export interface ForwardUsage { destination_id: string; name: string; kind: string; rings: number; answered: number; seconds: number }

// usageLine says in words what an outside number took in the last 24 hours.
export function usageLine(usage: ForwardUsage | undefined): string {
  if (!usage || !usage.rings) return "Last 24h: no call";
  const minutes = Math.round(usage.seconds / 60);
  return `Last 24h: ${usage.answered} answered of ${usage.rings} · ${minutes} min`;
}

interface NumberForm {
  id: string; name: string; kind: "pstn" | "sip"; target: string; enabled: boolean; config: Record<string, unknown>;
  callerAudio: "music" | "ringing" | "silence"; callerID: "company" | "caller";
  acceptKey: boolean; announcement: string; callLimit: string; maxMinutes: string;
}

const blankNumber: NumberForm = {
  id: "", name: "", kind: "pstn", target: "", enabled: true, config: {},
  callerAudio: "music", callerID: "company", acceptKey: false, announcement: "", callLimit: "", maxMinutes: "",
};

export function isOutsideNumber(kind: string): boolean {
  return kind === "pstn" || kind === "sip";
}

export function outsideNumberTarget(d: OutsideDestination): string {
  return String((d.kind === "pstn" ? d.config.phone_number : d.config.uri) || "");
}

export function forwardOptionsOf(config: Record<string, unknown>): ForwardOptions {
  return (config.forward && typeof config.forward === "object" ? config.forward : {}) as ForwardOptions;
}

// forwardSummary lists, in words, the options that differ from a plain
// automatic forward. A number with none of them returns an empty list.
export function forwardSummary(options: ForwardOptions): string[] {
  const parts: string[] = [];
  if (options.accept_key) parts.push("press 1 to accept");
  else if ((options.announcement || "").trim()) parts.push("announcement");
  if (options.caller_id === "caller") parts.push("shows the caller's number");
  if (options.caller_audio === "ringing") parts.push("caller hears ringing");
  if (options.caller_audio === "silence") parts.push("caller hears silence");
  if (options.concurrent_call_limit) parts.push(options.concurrent_call_limit === 1 ? "one call at a time" : `${options.concurrent_call_limit} calls at once`);
  if (options.max_duration_sec) parts.push(`calls end after ${Math.round(options.max_duration_sec / 60)} min`);
  return parts;
}

function numberFormFrom(d: OutsideDestination): NumberForm {
  const options = forwardOptionsOf(d.config);
  return {
    id: d.id, name: d.name, kind: d.kind === "sip" ? "sip" : "pstn", target: outsideNumberTarget(d), enabled: d.enabled, config: d.config,
    callerAudio: options.caller_audio || "music", callerID: options.caller_id || "company",
    acceptKey: Boolean(options.accept_key), announcement: options.announcement || "",
    callLimit: options.concurrent_call_limit ? String(options.concurrent_call_limit) : "",
    maxMinutes: options.max_duration_sec ? String(Math.round(options.max_duration_sec / 60)) : "",
  };
}

// numberConfigFrom keeps the destination's other settings and writes only the
// forwarding options that differ from the automatic defaults.
export function numberConfigFrom(f: NumberForm): Record<string, unknown> {
  const config: Record<string, unknown> = { ...f.config };
  delete config.forward;
  if (f.kind === "pstn") { delete config.uri; config.phone_number = f.target.trim(); } else { delete config.phone_number; config.uri = f.target.trim(); }
  const forward: ForwardOptions = {};
  if (f.callerAudio !== "music") forward.caller_audio = f.callerAudio;
  if (f.callerID === "caller") forward.caller_id = "caller";
  if (f.acceptKey) forward.accept_key = true;
  if (f.announcement.trim()) forward.announcement = f.announcement.trim();
  const limit = Math.floor(Number(f.callLimit));
  if (limit > 0) forward.concurrent_call_limit = limit;
  const minutes = Math.floor(Number(f.maxMinutes));
  if (minutes > 0) forward.max_duration_sec = minutes * 60;
  if (Object.keys(forward).length) config.forward = forward;
  return config;
}

function parseCodes(text: string): string[] {
  return text.split(/[\s,;]+/).map((code) => code.trim().replace(/^\+/, "")).filter(Boolean);
}

function formatCodes(codes: string[]): string {
  if (codes.includes("*")) return "any country";
  return codes.length ? codes.map((code) => `+${code}`).join(", ") : "none yet";
}

export function rulesFormFrom(rules: ForwardRules): RulesForm {
  const allowed = rules.allowed_country_codes || [];
  return {
    anyCountry: allowed.includes("*"),
    codes: allowed.filter((code) => code !== "*").join(", "),
    blockPremium: rules.block_premium,
    dialCodes: rules.dial_country_codes?.join(", "),
  };
}

export function rulesBody(form: RulesForm): Record<string, unknown> {
  return {
    allowed_country_codes: form.anyCountry ? ["*"] : parseCodes(form.codes),
    block_premium: form.blockPremium,
    ...(form.dialCodes === undefined ? {} : { dial_country_codes: parseCodes(form.dialCodes) }),
  };
}

async function send(url: string, body: Record<string, unknown>): Promise<Response> {
  const res = await fetch(url, { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error((await res.text()).trim() || `HTTP ${res.status}`);
  return res;
}

const inputClass = "h-8 w-full rounded border border-border bg-bg px-2 text-xs";
const labelClass = "mb-1 block text-xs text-text-muted";

export function OutsideNumbersSection({ api, destinations, onChanged }: { api: (path: string) => string; destinations: OutsideDestination[]; onChanged?: () => void }) {
  const [form, setForm] = useState<NumberForm | null>(null);
  const [rules, setRules] = useState<ForwardRules | null>(null);
  const [usage, setUsage] = useState<Record<string, ForwardUsage>>({});
  const [rulesForm, setRulesForm] = useState<RulesForm | null>(null);
  const [rulesError, setRulesError] = useState("");
  const [rulesAttempt, setRulesAttempt] = useState(0);
  const [status, setStatus] = useState("");
  const [busy, setBusy] = useState(false);
  const numbers = destinations.filter((d) => isOutsideNumber(d.kind));

  const applyRules = useCallback((next: ForwardRules) => {
    setRules(next);
    setRulesForm(rulesFormFrom(next));
  }, []);

  useEffect(() => {
    let live = true;
    setRulesError("");
    void (async () => {
      try {
        const res = await fetch(api("/routing/forwarding"), { credentials: "same-origin" });
        if (!res.ok) throw new Error((await res.text()).trim());
        const next = (await res.json()) as ForwardRules;
        if (live) applyRules(next);
        const used = await fetch(api("/routing/forwarding/usage"), { credentials: "same-origin" });
        if (used.ok && live) {
          const byNumber: Record<string, ForwardUsage> = {};
          for (const row of ((await used.json()) as { numbers?: ForwardUsage[] }).numbers || []) byNumber[row.destination_id] = row;
          setUsage(byNumber);
        }
      } catch (error) { if (live) setRulesError((error as Error).message || "Could not load the forwarding rules"); }
    })();
    return () => { live = false; };
  }, [api, applyRules, rulesAttempt]);

  const set = <K extends keyof NumberForm>(key: K, value: NumberForm[K]) => setForm((current) => (current ? { ...current, [key]: value } : current));
  const saveNumber = async () => {
    if (!form) return;
    setBusy(true);
    try {
      await send(api("/routing/destinations/save"), { id: form.id, name: form.name.trim(), kind: form.kind, config: numberConfigFrom(form), enabled: form.enabled });
      setStatus(form.id ? "Outside number saved. Publish a flow again for it to use the new settings." : "Outside number added");
      setForm(null);
      onChanged?.();
    } catch (error) { setStatus((error as Error).message || "Could not save the outside number"); } finally { setBusy(false); }
  };
  const setRule = (patch: Partial<RulesForm>) => setRulesForm((current) => (current ? { ...current, ...patch } : current));
  const saveRules = async () => {
    if (!rulesForm) return;
    setBusy(true);
    try {
      const res = await send(api("/routing/forwarding/save"), rulesBody(rulesForm));
      applyRules((await res.json()) as ForwardRules);
      setStatus("Rules saved");
    } catch (error) { setStatus((error as Error).message || "Could not save the forwarding rules"); } finally { setBusy(false); }
  };

  return (
    <section className="space-y-2 rounded border border-border p-3">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-sm font-semibold">Outside numbers</h3>
        {form ? null : <button type="button" onClick={() => setForm(blankNumber)} className="h-7 rounded border border-border px-2 text-xs">Add</button>}
      </div>
      <p className="text-xs text-text-muted">Phones outside this project that calls can be forwarded to: as a flow step, in a ring group, after a wait in a queue, or as a transfer target. Calls are forwarded on their own. Every option below is off until you turn it on.</p>

      {numbers.length ? (
        <ul className="space-y-1">
          {numbers.map((d) => {
            const summary = forwardSummary(forwardOptionsOf(d.config));
            return (
              <li key={d.id} className="flex items-start justify-between gap-2 rounded bg-bg-subtle/40 px-2 py-1 text-xs">
                <div className="min-w-0">
                  <p className="truncate font-medium">{d.name}{d.enabled ? "" : " (off)"}</p>
                  <p className="truncate text-text-muted">{outsideNumberTarget(d) || "No number"}</p>
                  <p className="text-text-dim">{summary.length ? summary.join(" · ") : "Forwards automatically"}</p>
                  <p className="text-text-dim">{usageLine(usage[d.id])}</p>
                </div>
                <button type="button" onClick={() => setForm(numberFormFrom(d))} className="shrink-0 text-accent">Edit</button>
              </li>
            );
          })}
        </ul>
      ) : <p className="text-xs text-text-dim">No outside number yet.</p>}

      {form ? (
        <div className="space-y-2 rounded border border-border p-2">
          <label className="block"><span className={labelClass}>Name</span><input value={form.name} onChange={(event) => set("name", event.target.value)} className={inputClass} placeholder="Duty mobile" /></label>
          {form.id ? null : (
            <label className="block"><span className={labelClass}>Type</span>
              <select value={form.kind} onChange={(event) => set("kind", event.target.value === "sip" ? "sip" : "pstn")} className={inputClass}>
                <option value="pstn">Telephone number</option>
                <option value="sip">SIP address</option>
              </select>
            </label>
          )}
          <label className="block"><span className={labelClass}>{form.kind === "pstn" ? "Telephone number (international format)" : "SIP address"}</span><input value={form.target} onChange={(event) => set("target", event.target.value)} className={inputClass} placeholder={form.kind === "pstn" ? "+33612345678" : "sip:desk@example.com"} /></label>
          <label className="block"><span className={labelClass}>While it rings, the caller hears</span>
            <select value={form.callerAudio} onChange={(event) => set("callerAudio", event.target.value as NumberForm["callerAudio"])} className={inputClass}>
              <option value="music">Hold music</option>
              <option value="ringing">Ringing</option>
              <option value="silence">Nothing</option>
            </select>
          </label>
          <label className="block"><span className={labelClass}>Number shown on the outside phone</span>
            <select value={form.callerID} onChange={(event) => set("callerID", event.target.value === "caller" ? "caller" : "company")} className={inputClass}>
              <option value="company">The company number that was called</option>
              <option value="caller">The caller's own number, when the carrier allows it</option>
            </select>
          </label>
          {form.callerID === "caller" ? <p className="text-xs text-text-dim">If the carrier refuses the caller's number, the phone rings again with the company number.</p> : null}
          <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={form.acceptKey} onChange={(event) => set("acceptKey", event.target.checked)} />Ask the person to press 1 before connecting the caller</label>
          {form.acceptKey ? <p className="text-xs text-text-dim">Keeps a voicemail or a pocket answer from taking the call. Without a press within 20 seconds the caller moves on.</p> : null}
          <label className="block"><span className={labelClass}>Message spoken to the person who answers (optional)</span>
            <textarea rows={2} value={form.announcement} onChange={(event) => set("announcement", event.target.value)} className="w-full rounded border border-border bg-bg px-2 py-1 text-xs" placeholder={form.acceptKey ? "You have a call from {{line}}. Press 1 to take the call." : "Call from the shop line."} />
          </label>
          <label className="block"><span className={labelClass}>Calls at once (empty: no limit)</span><input type="number" min="0" max="100" value={form.callLimit} onChange={(event) => set("callLimit", event.target.value)} className={inputClass} /></label>
          <label className="block"><span className={labelClass}>Longest call in minutes (empty: the project limit)</span><input type="number" min="0" value={form.maxMinutes} onChange={(event) => set("maxMinutes", event.target.value)} className={inputClass} /></label>
          {form.id ? <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={form.enabled} onChange={(event) => set("enabled", event.target.checked)} />Enabled</label> : null}
          <p className="rounded border border-warn/30 bg-warn/5 p-2 text-xs text-warn">A forwarded call is two carrier calls for as long as it lasts: the caller's and the one to this number.</p>
          <div className="flex gap-2">
            <button type="button" onClick={() => void saveNumber()} disabled={busy || !form.name.trim() || !form.target.trim()} className="h-8 flex-1 rounded bg-accent text-xs font-medium text-bg disabled:opacity-50">{form.id ? "Save" : "Add outside number"}</button>
            <button type="button" onClick={() => setForm(null)} className="h-8 rounded border border-border px-3 text-xs">Cancel</button>
          </div>
        </div>
      ) : null}

      <div className="space-y-2 border-t border-border pt-2">
        <h4 className="text-xs font-semibold">Forwarding and dialling rules</h4>
        {rulesForm ? (
          <>
            <p className="text-xs text-text-muted">Checked before every forward, whatever starts it.</p>
            <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={rulesForm.anyCountry} onChange={(event) => setRule({ anyCountry: event.target.checked })} />Allow forwarding to any country</label>
            {rulesForm.anyCountry ? null : (
              <label className="block"><span className={labelClass}>Countries calls can be forwarded to (calling codes, e.g. 33, 32)</span><input value={rulesForm.codes} onChange={(event) => setRule({ codes: event.target.value })} className={inputClass} placeholder="Empty: the countries of your own numbers" /></label>
            )}
            {rules ? <p className="text-xs text-text-dim">Allowed now: {formatCodes(rules.effective_country_codes || [])}</p> : null}
            {rulesForm.dialCodes === undefined ? null : (
              <label className="block"><span className={labelClass}>Countries ordinary outbound calls can reach (calling codes)</span><input value={rulesForm.dialCodes} onChange={(event) => setRule({ dialCodes: event.target.value })} className={inputClass} placeholder="Empty: any country" /></label>
            )}
            <label className="flex items-center gap-2 text-xs"><input type="checkbox" checked={rulesForm.blockPremium} onChange={(event) => setRule({ blockPremium: event.target.checked })} />Block premium-rate and satellite numbers</label>
            {rulesForm.dialCodes === undefined ? null : <p className="text-xs text-text-dim">The premium-rate and satellite block covers ordinary outbound calls as well as forwarded ones.</p>}
            <button type="button" onClick={() => void saveRules()} disabled={busy} className="h-8 w-full rounded border border-border text-xs disabled:opacity-50">Save rules</button>
          </>
        ) : rulesError ? (
          <p role="alert" className="text-xs text-error">The rules could not be loaded: {rulesError} <button type="button" onClick={() => setRulesAttempt((n) => n + 1)} className="underline">Retry</button></p>
        ) : <p className="text-xs text-text-dim">Loading the rules…</p>}
      </div>
      {status ? <p className="text-xs text-text-muted">{status}</p> : null}
    </section>
  );
}
