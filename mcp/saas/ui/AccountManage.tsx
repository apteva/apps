// Account management cards: wallet, add-ons, API keys and metadata.

import { useState } from "react";
import { errorText, fmtAgo, fmtDate, fmtMicros, fmtMoney, newIdempotencyKey, statusLabel, useApi, useLoad } from "./lib";
import type { Account } from "./lib";
import { Badge, Button, CONTROL, Card, Dialog, Empty, Field, Mono, Notice, grid } from "./parts";

function useAction(onDone?: () => Promise<void> | void) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const run = async (label: string, fn: () => Promise<unknown>): Promise<unknown> => {
    setBusy(label);
    setError("");
    try {
      const out = await fn();
      await onDone?.();
      return out;
    } catch (e) {
      setError(errorText(e));
      return undefined;
    } finally {
      setBusy("");
    }
  };
  return { busy, error, setError, run };
}

function openUrl(url?: string) {
  if (url) window.open(url, "_blank", "noopener,noreferrer");
}

// ── Wallet ─────────────────────────────────────────────────────────

export function WalletCard({ account, onChanged }: { account: Account; onChanged: () => Promise<void> }) {
  const api = useApi();
  const w = account.wallet?.wallet;
  const reload = account.wallet?.auto_reload as { enabled?: boolean; price_cents?: number } | undefined;
  const [dialog, setDialog] = useState<"" | "topup" | "settings">("");
  if (!w) return null;
  const low = w.low_state === "low" || (w.low_threshold !== undefined && w.available < w.low_threshold);
  return (
    <Card title="Wallet" actions={<>
      <Button onClick={() => setDialog("settings")}>Settings</Button>
      <Button kind="primary" onClick={() => setDialog("topup")}>Top up</Button>
    </>}>
      <div className="flex items-baseline gap-2">
        <span className={`text-2xl font-semibold tabular-nums ${low ? "text-warn" : ""}`}>{fmtMicros(w.available, w.unit)}</span>
        {w.held > 0 && <span className="text-xs text-text-dim">{fmtMicros(w.held, w.unit)} held</span>}
      </div>
      <div className="text-xs text-text-dim mt-1 space-y-0.5">
        {w.low_threshold !== undefined && <div>Low below {fmtMicros(w.low_threshold, w.unit)}{low ? " (low now)" : ""}</div>}
        <div>Automatic top-up: {reload?.enabled ? `on, ${fmtMoney(reload.price_cents || 0, w.unit)}` : "off"}</div>
      </div>
      {dialog === "topup" && <TopupDialog account={account} onClose={() => setDialog("")} onDone={onChanged} />}
      {dialog === "settings" && (
        <WalletSettingsDialog account={account} unit={w.unit} lowThreshold={w.low_threshold} reload={reload}
          onClose={() => setDialog("")} onDone={async () => { setDialog(""); await onChanged(); }} api={api} />
      )}
    </Card>
  );
}

function TopupDialog({ account, onClose, onDone }: { account: Account; onClose: () => void; onDone: () => Promise<void> }) {
  const api = useApi();
  const [amount, setAmount] = useState("20");
  const [save, setSave] = useState(true);
  const [url, setUrl] = useState("");
  const { busy, error, run } = useAction(onDone);
  const submit = () => run("topup", async () => {
    const cents = Math.round(Number(amount) * 100);
    if (!Number.isFinite(cents) || cents <= 0) throw new Error("Enter an amount above zero.");
    const out = await api.call<{ checkout_url?: string }>("saas_account_wallet_topup", {
      account_id: account.id, amount_cents: cents, save_payment_method: save, idempotency_key: newIdempotencyKey(`topup:${account.id}`),
    });
    setUrl(out.checkout_url || "");
  });
  return (
    <Dialog title="Top up wallet" onClose={onClose} footer={url ? <>
      <Button onClick={() => openUrl(url)}>Open payment page</Button>
      <Button onClick={onClose}>Done</Button>
    </> : <>
      <Button onClick={onClose}>Cancel</Button>
      <Button kind="primary" busy={busy === "topup"} onClick={submit}>Create invoice</Button>
    </>}>
      {url ? <Notice>The top-up is credited once the customer pays. Share the payment page.</Notice> : (
        <>
          <Field label={`Amount (${(account.wallet?.wallet?.unit || "usd").toUpperCase()})`} hint="Billed as a one-off invoice; VAT applies.">
            <input value={amount} onChange={(e) => setAmount(e.target.value)} className={CONTROL} inputMode="decimal" />
          </Field>
          <label className="flex items-center gap-2 text-xs text-text-dim">
            <input type="checkbox" checked={save} onChange={(e) => setSave(e.target.checked)} />
            Save the card for automatic top-ups
          </label>
        </>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

function WalletSettingsDialog({ account, unit, lowThreshold, reload, onClose, onDone, api }: {
  account: Account;
  unit: string;
  lowThreshold?: number;
  reload?: { enabled?: boolean; price_cents?: number };
  onClose: () => void;
  onDone: () => Promise<void>;
  api: ReturnType<typeof useApi>;
}) {
  const [low, setLow] = useState(lowThreshold !== undefined ? String(lowThreshold / 1_000_000) : "");
  const [enabled, setEnabled] = useState(Boolean(reload?.enabled));
  const [amount, setAmount] = useState(reload?.price_cents ? String(reload.price_cents / 100) : "20");
  const { busy, error, run } = useAction(onDone);
  const submit = () => run("save", async () => {
    const args: Record<string, unknown> = { account_id: account.id };
    if (low.trim() !== "") {
      const micros = Math.round(Number(low) * 1_000_000);
      if (!Number.isFinite(micros) || micros < 0) throw new Error("Low threshold must be zero or more.");
      args.low_threshold_micros = micros;
    }
    if (enabled) {
      const cents = Math.round(Number(amount) * 100);
      if (!Number.isFinite(cents) || cents <= 0) throw new Error("Top-up amount must be above zero.");
      args.auto_topup = { enabled: true, amount_cents: cents };
    } else if (reload?.enabled) {
      args.auto_topup = { enabled: false };
    }
    await api.call("saas_account_wallet_settings_set", args);
  });
  return (
    <Dialog title="Wallet settings" onClose={onClose} footer={<>
      <Button onClick={onClose}>Cancel</Button>
      <Button kind="primary" busy={busy === "save"} onClick={submit}>Save</Button>
    </>}>
      <Field label={`Low balance below (${unit.toUpperCase()})`}>
        <input value={low} onChange={(e) => setLow(e.target.value)} className={CONTROL} inputMode="decimal" />
      </Field>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        Top up automatically when the balance is low
      </label>
      {enabled && (
        <Field label={`Top-up amount (${unit.toUpperCase()})`} hint="Charged to the saved card. Needs a card saved by an earlier top-up.">
          <input value={amount} onChange={(e) => setAmount(e.target.value)} className={CONTROL} inputMode="decimal" />
        </Field>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

// ── Add-ons ────────────────────────────────────────────────────────

interface AccountAddon {
  id: string;
  addon_key: string;
  quantity: number;
  status: string;
  payment: string;
  unit_amount_cents: number;
  currency: string;
  settings?: { mode?: string; monthly_limit_micros?: number; allowed_until?: string };
  period_end?: string;
  cancel_at?: string;
  grace_until?: string;
  error?: string;
  name?: string;
}

interface AvailableAddon {
  key: string;
  name: string;
  description?: string;
  catalog_price_id?: number;
  quantity?: { min: number; max: number };
}

export function AddonsCard({ account, version, onChanged }: { account: Account; version: number; onChanged: () => Promise<void> }) {
  const api = useApi();
  const data = useLoad(() => api.call<{ addons: AccountAddon[]; available?: AvailableAddon[] }>("saas_account_addons_list", { account_id: account.id, available: true }), [api, account.id, version]);
  const [dialog, setDialog] = useState<{ kind: "add" } | { kind: "edit"; addon: AccountAddon } | null>(null);
  const reloadAll = async () => { await data.reload(); await onChanged(); };
  const { busy, error, run } = useAction(reloadAll);
  const addons = data.data?.addons || [];
  const available = (data.data?.available || []).filter((a) => !addons.some((x) => x.addon_key === a.key && x.status !== "removed"));
  const names = new Map((data.data?.available || []).map((a) => [a.key, a.name]));
  if (data.data && addons.length === 0 && available.length === 0) return null;

  return (
    <Card title="Add-ons" padded={false} actions={available.length > 0 ? <Button onClick={() => setDialog({ kind: "add" })}>Add</Button> : undefined}>
      {error && <div className="p-3"><Notice kind="error">{error}</Notice></div>}
      {data.loading && !data.data ? <Empty>Loading...</Empty> : addons.length === 0 ? <Empty>No add-ons. {available.length} available on this plan.</Empty> : (
        <ul className="divide-y divide-border">
          {addons.map((x) => (
            <li key={x.id} className="px-4 py-2.5 flex flex-wrap items-center gap-2 text-sm">
              <span className="font-medium">{x.name || names.get(x.addon_key) || x.addon_key}</span>
              <Badge status={x.status} />
              {x.quantity > 1 && <span className="text-xs text-text-dim">× {x.quantity}</span>}
              <span className="text-xs text-text-dim">
                {x.unit_amount_cents ? `${fmtMoney(x.unit_amount_cents * Math.max(1, x.quantity), x.currency)} / month, ${x.payment}` : "free"}
                {x.settings?.mode ? ` · past allowance: ${x.settings.mode}` : ""}
                {x.cancel_at ? ` · ends ${fmtDate(x.cancel_at)}` : x.period_end ? ` · renews ${fmtDate(x.period_end)}` : ""}
              </span>
              {x.error && <span className="text-xs text-red truncate">{x.error}</span>}
              <span className="ml-auto flex gap-1">
                {x.status === "active" && <Button kind="ghost" onClick={() => setDialog({ kind: "edit", addon: x })}>Edit</Button>}
                {x.settings?.mode === "ask" || x.settings?.mode === "pause" ? (
                  <Button kind="ghost" busy={busy === `allow:${x.addon_key}`}
                    onClick={() => run(`allow:${x.addon_key}`, () => api.call("saas_account_addon_allow", { account_id: account.id, addon_key: x.addon_key }))}>
                    Allow this period
                  </Button>
                ) : null}
                {["active", "awaiting_payment", "provisioning", "failed"].includes(x.status) && (
                  <Button kind="ghost" busy={busy === `cancel:${x.addon_key}`}
                    onClick={() => run(`cancel:${x.addon_key}`, () => api.call("saas_account_addon_cancel", { account_id: account.id, addon_key: x.addon_key, at_period_end: x.status === "active" }))}>
                    {x.status === "active" ? "Cancel at period end" : "Cancel"}
                  </Button>
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
      {dialog?.kind === "add" && <AddAddonDialog account={account} available={available} onClose={() => setDialog(null)} onDone={reloadAll} />}
      {dialog?.kind === "edit" && <EditAddonDialog account={account} addon={dialog.addon} onClose={() => setDialog(null)} onDone={async () => { setDialog(null); await reloadAll(); }} />}
    </Card>
  );
}

function AddAddonDialog({ account, available, onClose, onDone }: {
  account: Account;
  available: AvailableAddon[];
  onClose: () => void;
  onDone: () => Promise<void>;
}) {
  const api = useApi();
  const [key, setKey] = useState(available[0]?.key || "");
  const [quantity, setQuantity] = useState("1");
  const [payment, setPayment] = useState("wallet");
  const [result, setResult] = useState<{ activated?: boolean; reason?: string; checkout_url?: string; status?: string } | null>(null);
  const { busy, error, run } = useAction(onDone);
  const addon = available.find((a) => a.key === key);
  const submit = () => run("add", async () => {
    const out = await api.call<{ activated?: boolean; reason?: string; checkout_url?: string; addon?: { status: string } }>("saas_account_addon_activate", {
      account_id: account.id, addon_key: key, quantity: Number(quantity) || 1,
      payment: addon?.catalog_price_id ? payment : undefined, idempotency_key: newIdempotencyKey(`addon:${account.id}:${key}`),
    });
    setResult({ ...out, status: out.addon?.status });
  });
  return (
    <Dialog title="Add an add-on" onClose={onClose} footer={result ? <>
      {result.checkout_url && <Button onClick={() => openUrl(result.checkout_url)}>Open payment page</Button>}
      <Button onClick={onClose}>Done</Button>
    </> : <>
      <Button onClick={onClose}>Cancel</Button>
      <Button kind="primary" busy={busy === "add"} disabled={!key} onClick={submit}>Add</Button>
    </>}>
      {result ? (
        result.activated === false && result.reason
          ? <Notice kind="warn">Not added: {statusLabel(result.reason || "refused")}{result.reason === "no_credit" ? ". Top up the wallet first." : "."}</Notice>
          : <Notice>{result.checkout_url ? "Added once the customer pays." : `Add-on ${statusLabel(result.status || "added")}.`}</Notice>
      ) : (
        <>
          <Field label="Add-on">
            <select value={key} onChange={(e) => setKey(e.target.value)} className={CONTROL}>
              {available.map((a) => <option key={a.key} value={a.key}>{a.name}</option>)}
            </select>
          </Field>
          {addon?.description && <p className="text-xs text-text-dim">{addon.description}</p>}
          <div style={grid("1fr 1fr")}>
            <Field label="Quantity" hint={addon?.quantity ? `${addon.quantity.min} to ${addon.quantity.max}` : undefined}>
              <input value={quantity} onChange={(e) => setQuantity(e.target.value)} className={CONTROL} inputMode="numeric" />
            </Field>
            {addon?.catalog_price_id ? (
              <Field label="Pay from">
                <select value={payment} onChange={(e) => setPayment(e.target.value)} className={CONTROL}>
                  <option value="wallet">Wallet</option>
                  <option value="card">Card (subscription)</option>
                </select>
              </Field>
            ) : <Field label="Price"><div className="text-sm py-1.5">Free</div></Field>}
          </div>
        </>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

function EditAddonDialog({ account, addon, onClose, onDone }: {
  account: Account;
  addon: AccountAddon;
  onClose: () => void;
  onDone: () => Promise<void>;
}) {
  const api = useApi();
  const [quantity, setQuantity] = useState(String(addon.quantity));
  const [mode, setMode] = useState(addon.settings?.mode || "pay");
  const [cap, setCap] = useState(addon.settings?.monthly_limit_micros ? String(addon.settings.monthly_limit_micros / 1_000_000) : "");
  const [url, setUrl] = useState("");
  const { busy, error, run } = useAction();
  const submit = () => run("save", async () => {
    const q = Number(quantity);
    if (q !== addon.quantity) {
      const out = await api.call<{ checkout_url?: string }>("saas_account_addon_update", {
        account_id: account.id, addon_key: addon.addon_key, quantity: q, idempotency_key: newIdempotencyKey(`addon-qty:${account.id}:${addon.addon_key}`),
      });
      if (out.checkout_url) setUrl(out.checkout_url);
    }
    const limit = cap.trim() === "" ? 0 : Math.round(Number(cap) * 1_000_000);
    if (mode !== (addon.settings?.mode || "pay") || limit !== (addon.settings?.monthly_limit_micros || 0)) {
      await api.call("saas_account_addon_settings_set", { account_id: account.id, addon_key: addon.addon_key, mode, monthly_limit_micros: mode === "pay" ? limit : undefined });
    }
  });
  return (
    <Dialog title={`Edit ${addon.name || addon.addon_key}`} onClose={onClose} footer={url ? <>
      <Button onClick={() => openUrl(url)}>Open payment page</Button>
      <Button onClick={() => onDone()}>Done</Button>
    </> : <>
      <Button onClick={onClose}>Cancel</Button>
      <Button kind="primary" busy={busy === "save"} onClick={async () => { await submit(); if (!url) await onDone(); }}>Save</Button>
    </>}>
      <Field label="Quantity" hint="An increase is charged now for the rest of the period; a decrease applies at renewal.">
        <input value={quantity} onChange={(e) => setQuantity(e.target.value)} className={CONTROL} inputMode="numeric" />
      </Field>
      <Field label="Past the included allowance">
        <select value={mode} onChange={(e) => setMode(e.target.value)} className={CONTROL}>
          <option value="pay">Charge the wallet</option>
          <option value="ask">Ask first (refuse until allowed)</option>
          <option value="pause">Pause</option>
        </select>
      </Field>
      {mode === "pay" && (
        <Field label="Monthly cap" hint="Empty or 0 means no cap.">
          <input value={cap} onChange={(e) => setCap(e.target.value)} className={CONTROL} inputMode="decimal" />
        </Field>
      )}
      {url && <Notice>The extra quantity applies once the customer pays.</Notice>}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

// ── API keys ───────────────────────────────────────────────────────

interface AccountKey { id: string; label: string; display: string; status: string; provider_app: string; created_at: string; revoked_at?: string }

export function KeysCard({ account, version }: { account: Account; version: number }) {
  const api = useApi();
  const data = useLoad(() => api.call<{ keys: AccountKey[] }>("saas_account_keys_list", { account_id: account.id }), [api, account.id, version]);
  const [creating, setCreating] = useState(false);
  const { busy, error, run } = useAction(() => data.reload());
  const keys = data.data?.keys || [];
  // Plans without a credential provider answer with an error; hide the card then.
  if (data.error && keys.length === 0) return null;
  if (data.data && keys.length === 0 && account.status !== "active") return null;
  return (
    <Card title="API keys" padded={false} actions={account.status === "active" ? <Button onClick={() => setCreating(true)}>New key</Button> : undefined}>
      {error && <div className="p-3"><Notice kind="error">{error}</Notice></div>}
      {data.loading && !data.data ? <Empty>Loading...</Empty> : keys.length === 0 ? <Empty>No keys.</Empty> : (
        <ul className="divide-y divide-border">
          {keys.map((k) => (
            <li key={k.id} className="px-4 py-2 flex items-center gap-2 text-sm">
              <span className="min-w-0 flex-1">
                <span className="block truncate">{k.label || "Unnamed key"}</span>
                <span className="block text-xs text-text-dim"><Mono>{k.display}</Mono> · {fmtAgo(k.created_at)}</span>
              </span>
              <Badge status={k.status} />
              {k.status === "active" && (
                <Button kind="ghost" busy={busy === k.id}
                  onClick={() => run(k.id, () => api.call("saas_account_keys_revoke", { account_id: account.id, key_id: k.id }))}>Revoke</Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {creating && <NewKeyDialog account={account} onClose={() => setCreating(false)} onDone={() => data.reload()} />}
    </Card>
  );
}

function NewKeyDialog({ account, onClose, onDone }: { account: Account; onClose: () => void; onDone: () => Promise<void> }) {
  const api = useApi();
  const [label, setLabel] = useState("");
  const [secret, setSecret] = useState<{ token: string; base_url?: string } | null>(null);
  const { busy, error, run } = useAction(onDone);
  const submit = () => run("create", async () => {
    const out = await api.call<{ token: string; base_url?: string }>("saas_account_keys_create", { account_id: account.id, label: label.trim() });
    setSecret(out);
  });
  return (
    <Dialog title="New API key" onClose={onClose} footer={secret ? <Button onClick={onClose}>Done</Button> : <>
      <Button onClick={onClose}>Cancel</Button>
      <Button kind="primary" busy={busy === "create"} onClick={submit}>Create key</Button>
    </>}>
      {secret ? (
        <>
          <Notice kind="warn">Copy the key now. It is not shown again.</Notice>
          <input readOnly value={secret.token} onFocus={(e) => e.currentTarget.select()} className={`${CONTROL} font-mono`} />
          {secret.base_url && <div className="text-xs text-text-dim">Base URL: <Mono>{secret.base_url}</Mono></div>}
        </>
      ) : (
        <Field label="Label">
          <input value={label} onChange={(e) => setLabel(e.target.value)} className={CONTROL} placeholder="Production" />
        </Field>
      )}
      {error && <Notice kind="error">{error}</Notice>}
    </Dialog>
  );
}

// ── Metadata ───────────────────────────────────────────────────────

// Keys SaaS writes itself (see account_metadata.go saasOwnedAccountKeys).
const SAAS_KEYS = new Set([
  "checkout_id", "subscription_id", "checkout_status", "trial_ends_at", "payment_required_at", "payment_method_missing",
  "payment_method_id", "trial_reminder_sent_at", "trial_reminder_attempted_at", "past_due_since", "unpaid_grace_until",
  "cancel_at_period_end", "cancel_scheduled", "subscription_cancel", "cancel_grace", "cancel_grace_until", "provisioning",
  "included_usage_state", "previous_plan_key", "plan_changed_at", "last_plan_change_id", "connections", "addons",
]);

function showValue(v: unknown): string {
  if (typeof v === "string") return v;
  return JSON.stringify(v);
}

export function MetadataCard({ account, onChanged }: { account: Account; onChanged: () => Promise<void> }) {
  const api = useApi();
  const meta = (account.metadata || {}) as Record<string, unknown>;
  const custom = Object.entries(meta).filter(([k]) => !SAAS_KEYS.has(k));
  const system = Object.entries(meta).filter(([k]) => SAAS_KEYS.has(k));
  const [editing, setEditing] = useState<{ key: string; value: string; isNew: boolean } | null>(null);
  const [showSystem, setShowSystem] = useState(false);
  const { busy, error, run } = useAction(onChanged);
  const save = () => editing && run("save", async () => {
    const key = editing.key.trim();
    if (!key) throw new Error("Key is required.");
    let value: unknown = editing.value;
    const raw = editing.value.trim();
    if (raw === "true" || raw === "false" || raw === "null" || /^-?\d+(\.\d+)?$/.test(raw) || raw.startsWith("{") || raw.startsWith("[") || raw.startsWith("\"")) {
      try { value = JSON.parse(raw); } catch { value = editing.value; }
    }
    await api.call("saas_account_metadata_set", { account_id: account.id, metadata: { [key]: value } });
    setEditing(null);
  });
  const remove = (key: string) => run(`rm:${key}`, () => api.call("saas_account_metadata_set", { account_id: account.id, metadata: { [key]: null } }));

  return (
    <Card title="Metadata" padded={false} actions={<Button onClick={() => setEditing({ key: "", value: "", isNew: true })}>Add</Button>}>
      {error && <div className="p-3"><Notice kind="error">{error}</Notice></div>}
      {custom.length === 0 ? <Empty>No custom keys.</Empty> : (
        <ul className="divide-y divide-border">
          {custom.map(([k, v]) => (
            <li key={k} className="px-4 py-2 flex items-center gap-2 text-sm">
              <span className="font-mono text-xs truncate" style={{ maxWidth: "45%" }} title={k}>{k}</span>
              <span className="truncate flex-1 min-w-0 text-xs text-text-dim" title={showValue(v)}>{showValue(v)}</span>
              <Button kind="ghost" onClick={() => setEditing({ key: k, value: showValue(v), isNew: false })}>Edit</Button>
              <Button kind="ghost" busy={busy === `rm:${k}`} onClick={() => remove(k)}>Remove</Button>
            </li>
          ))}
        </ul>
      )}
      {system.length > 0 && (
        <div className="px-4 py-2 border-t border-border">
          <button type="button" className="text-xs text-text-dim hover:text-text" onClick={() => setShowSystem(!showSystem)}>
            {showSystem ? "Hide" : "Show"} {system.length} keys SaaS manages
          </button>
          {showSystem && (
            <pre className="mt-2 text-xs font-mono whitespace-pre-wrap break-all text-text-dim">{JSON.stringify(Object.fromEntries(system), null, 2)}</pre>
          )}
        </div>
      )}
      {editing && (
        <Dialog title={editing.isNew ? "Add metadata" : `Edit ${editing.key}`} onClose={() => setEditing(null)} footer={<>
          <Button onClick={() => setEditing(null)}>Cancel</Button>
          <Button kind="primary" busy={busy === "save"} onClick={save}>Save</Button>
        </>}>
          {editing.isNew && (
            <Field label="Key">
              <input value={editing.key} onChange={(e) => setEditing({ ...editing, key: e.target.value })} className={`${CONTROL} font-mono`} />
            </Field>
          )}
          <Field label="Value" hint="Text, or JSON (number, true/false, object, list).">
            <textarea value={editing.value} onChange={(e) => setEditing({ ...editing, value: e.target.value })} rows={4} className={`${CONTROL} font-mono`} />
          </Field>
          {error && <Notice kind="error">{error}</Notice>}
        </Dialog>
      )}
    </Card>
  );
}
