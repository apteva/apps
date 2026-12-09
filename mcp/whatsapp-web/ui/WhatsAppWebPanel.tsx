import { useCallback, useEffect, useRef, useState } from "react";

const API = "/api/apps/whatsapp-web";

interface NativePanelProps {
  appName: string;
  installId: number;
  projectId: string;
}

interface Account {
  status: string;
  connected: boolean;
  logged_in: boolean;
  jid?: string;
  phone?: string;
  push_name?: string;
  business_name?: string;
  platform?: string;
  qr_event?: string;
  has_qr: boolean;
  qr_version: number;
  last_error?: string;
}

interface MessageRow {
  id: number;
  direction: "in" | "out";
  from: string;
  to: string;
  chat_jid?: string;
  chat_type?: "direct" | "group";
  chat_name?: string;
  sender_name?: string;
  mentions_me?: boolean;
  message_id: string;
  body_text: string;
  status: string;
  occurred_at: string;
}

type Filter = "" | "direct" | "group";

type Phase = "loading" | "connected" | "pairing" | "connecting" | "offline" | "unpaired";

const EMPTY: Account = { status: "loading", connected: false, logged_in: false, has_qr: false, qr_version: 0 };

function phaseOf(a: Account): Phase {
  if (a.status === "loading") return "loading";
  if (a.connected && a.logged_in) return "connected";
  if (a.has_qr) return "pairing";
  if (a.status === "connecting" || a.status === "pairing") return "connecting";
  if (a.jid) return "offline";
  return "unpaired";
}

export default function WhatsAppWebPanel({ projectId }: NativePanelProps) {
  const [account, setAccount] = useState<Account>(EMPTY);
  const [messages, setMessages] = useState<MessageRow[]>([]);
  const [busy, setBusy] = useState("");
  const [filter, setFilter] = useState<Filter>("");
  const [error, setError] = useState("");
  const alive = useRef(true);

  const url = useCallback(
    (path: string) => {
      const sep = path.includes("?") ? "&" : "?";
      return projectId ? `${API}${path}${sep}project_id=${encodeURIComponent(projectId)}` : `${API}${path}`;
    },
    [projectId],
  );

  const load = useCallback(async () => {
    try {
      const [statusRes, msgRes] = await Promise.all([
        fetch(url("/status"), { credentials: "same-origin" }),
        fetch(url(`/messages?limit=50${filter ? `&chat_type=${filter}` : ""}`), { credentials: "same-origin" }),
      ]);
      if (!alive.current) return;
      if (statusRes.ok) {
        const data = await statusRes.json();
        setAccount({ ...EMPTY, ...(data.account ?? data) });
      }
      if (msgRes.ok) {
        const data = await msgRes.json();
        setMessages(data.messages ?? []);
      }
    } catch (e) {
      if (alive.current) setError((e as Error).message);
    }
  }, [url, filter]);

  const phase = phaseOf(account);
  const fastPoll = phase === "pairing" || phase === "connecting" || phase === "loading";

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  useEffect(() => {
    load();
    const id = window.setInterval(load, fastPoll ? 2000 : 8000);
    return () => window.clearInterval(id);
  }, [load, fastPoll]);

  const post = async (path: string, label: string) => {
    setBusy(label);
    setError("");
    try {
      const res = await fetch(url(path), { method: "POST", credentials: "same-origin" });
      const text = await res.text();
      let data: any = {};
      try {
        data = text ? JSON.parse(text) : {};
      } catch {
        data = { error: text };
      }
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      if (data.account) setAccount({ ...EMPTY, ...data.account });
      await load();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy("");
    }
  };

  const logout = () => {
    const who = account.business_name || account.push_name || account.phone || "this account";
    if (!window.confirm(`Unlink ${who}? The device is removed from WhatsApp and you will need to scan a new QR code to reconnect.`)) return;
    post("/logout", "logout");
  };

  const name = account.business_name || account.push_name || account.phone || "No account linked";
  const btn = "px-3 py-1.5 text-xs border border-border rounded hover:bg-bg-input disabled:opacity-50";

  return (
    <div className="min-h-full bg-bg text-text">
      <div className="px-4 py-3 border-b border-border flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold">WhatsApp Web</h2>
        <StatusBadge phase={phase} />
        <div className="ml-auto flex flex-wrap gap-2">
          {phase === "pairing" || phase === "connecting" ? (
            <button className={btn} disabled={!!busy} onClick={() => post("/disconnect", "cancel")}>
              Cancel
            </button>
          ) : null}
          {phase === "unpaired" || phase === "offline" ? (
            <button className="px-3 py-1.5 text-xs bg-accent text-bg rounded disabled:opacity-50" disabled={!!busy} onClick={() => post("/connect", "connect")}>
              {busy === "connect" ? "Starting…" : phase === "offline" ? "Reconnect" : "Link a phone"}
            </button>
          ) : null}
          {phase === "connected" ? (
            <button className={btn} disabled={!!busy} onClick={() => post("/disconnect", "disconnect")}>
              Disconnect
            </button>
          ) : null}
          {account.jid ? (
            <button className="px-3 py-1.5 text-xs border border-red text-red rounded hover:bg-red/10 disabled:opacity-50" disabled={!!busy} onClick={logout}>
              {busy === "logout" ? "Unlinking…" : "Unlink"}
            </button>
          ) : null}
        </div>
      </div>

      {error || account.last_error ? (
        <div className="mx-4 mt-3 rounded border border-error/30 bg-error/10 px-3 py-2 text-xs text-error">
          {error || account.last_error}
        </div>
      ) : null}

      <div className="p-4 grid grid-cols-1 lg:grid-cols-3 gap-5">
        <section className="space-y-4">
          <div className="rounded border border-border bg-bg-card p-3">
            <div className="text-xs uppercase tracking-wide text-text-dim font-medium mb-2">Linked account</div>
            <div className="text-sm font-semibold truncate">{name}</div>
            {account.jid ? (
              <dl className="mt-3 space-y-1.5 text-xs">
                <Row label="Phone" value={account.phone} />
                <Row label="Name" value={account.push_name} />
                {account.business_name ? <Row label="Business" value={account.business_name} /> : null}
                <Row label="Platform" value={account.platform} />
              </dl>
            ) : (
              <p className="mt-1 text-xs text-text-muted">Link a WhatsApp or WhatsApp Business phone to send and receive messages.</p>
            )}
          </div>

          {phase === "pairing" ? (
            <div className="rounded border border-border bg-bg-card p-3">
              <div className="text-xs uppercase tracking-wide text-text-dim font-medium mb-2">Scan with your phone</div>
              <div className="flex justify-center">
                <div className="rounded bg-white p-3">
                  <img
                    key={account.qr_version}
                    src={url(`/qr.png?v=${account.qr_version}`)}
                    alt="WhatsApp pairing QR code"
                    className="h-56 w-56"
                  />
                </div>
              </div>
              <ol className="mt-3 space-y-1 text-xs text-text-muted list-decimal list-inside">
                <li>Open WhatsApp on the phone.</li>
                <li>Go to Settings, then Linked devices.</li>
                <li>Tap Link a device and scan this code.</li>
              </ol>
              <p className="mt-2 text-xs text-text-dim">The code refreshes automatically.</p>
            </div>
          ) : null}

          {phase === "connecting" ? (
            <div className="rounded border border-border bg-bg-card p-3 text-xs text-text-muted">Connecting to WhatsApp…</div>
          ) : null}

          <p className="text-xs text-text-dim">
            Uses WhatsApp's Linked devices feature, not the official WhatsApp Business Platform API. One-to-one chats and groups are recorded; status updates, broadcast lists and channels are ignored.
          </p>
        </section>

        <section className="lg:col-span-2 min-w-0">
          <div className="mb-2 flex items-center gap-2">
            <h3 className="text-sm font-semibold">Recent messages</h3>
            <div className="flex rounded border border-border text-xs">
              {([["", "All"], ["direct", "Direct"], ["group", "Groups"]] as [Filter, string][]).map(([value, label]) => (
                <button
                  key={label}
                  className={`px-2 py-1 ${filter === value ? "bg-bg-input text-text" : "text-text-muted hover:bg-bg-hover"}`}
                  onClick={() => setFilter(value)}
                >
                  {label}
                </button>
              ))}
            </div>
            <button className={`ml-auto ${btn}`} onClick={load}>
              Refresh
            </button>
          </div>
          <div className="rounded border border-border divide-y divide-border">
            {messages.map((m) => {
              const isGroup = m.chat_type === "group";
              const peer = m.direction === "in" ? m.from : m.to;
              const title = isGroup ? m.chat_name || "Group" : (m.direction === "in" && m.sender_name ? m.sender_name : peer) || "Unknown";
              const detail = isGroup
                ? m.direction === "in"
                  ? m.sender_name ? `${m.sender_name} · ${m.from}` : m.from
                  : "You"
                : m.direction === "in" && m.sender_name
                  ? peer
                  : "";
              return (
                <div key={m.id} className="flex items-start gap-3 px-3 py-2">
                  {isGroup ? <GroupIcon /> : <DirectionIcon direction={m.direction} />}
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 text-xs">
                      <span className="font-medium truncate">{title}</span>
                      {detail ? <span className="truncate text-text-dim">{detail}</span> : null}
                      {m.mentions_me ? <span className="shrink-0 rounded bg-accent/10 px-1.5 py-0.5 text-accent">Mentions you</span> : null}
                      <span className="ml-auto shrink-0 text-text-dim">{formatTime(m.occurred_at)}</span>
                    </div>
                    <div className="mt-0.5 text-sm break-words whitespace-pre-wrap">{m.body_text}</div>
                  </div>
                  {m.direction === "out" ? <DeliveryStatus status={m.status} /> : null}
                </div>
              );
            })}
            {!messages.length ? (
              <div className="px-3 py-8 text-center text-xs text-text-muted">
                {phase === "connected" ? "No messages yet. New one-to-one messages appear here." : "No messages yet."}
              </div>
            ) : null}
          </div>
        </section>
      </div>
    </div>
  );
}

function Row({ label, value }: { label: string; value?: string }) {
  return (
    <div className="flex gap-2">
      <dt className="w-20 shrink-0 text-text-dim">{label}</dt>
      <dd className="min-w-0 break-all">{value || "-"}</dd>
    </div>
  );
}

function StatusBadge({ phase }: { phase: Phase }) {
  const map: Record<Phase, [string, string]> = {
    loading: ["Loading", "bg-bg-input text-text-dim"],
    connected: ["Connected", "bg-green/10 text-green"],
    pairing: ["Waiting for scan", "bg-yellow-500/10 text-yellow"],
    connecting: ["Connecting", "bg-yellow-500/10 text-yellow"],
    offline: ["Offline", "bg-red/10 text-red"],
    unpaired: ["Not linked", "bg-bg-input text-text-muted"],
  };
  const [label, cls] = map[phase];
  return <span className={`rounded px-2 py-0.5 text-xs font-medium ${cls}`}>{label}</span>;
}

function DirectionIcon({ direction }: { direction: "in" | "out" }) {
  // Arrow into the tray for received, out of it for sent.
  const d = direction === "in" ? "M12 4v10m0 0l-4-4m4 4l4-4M5 19h14" : "M12 15V5m0 0L8 9m4-4l4 4M5 19h14";
  return (
    <span className="mt-0.5 shrink-0 text-text-dim" title={direction === "in" ? "Received" : "Sent"}>
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d={d} />
      </svg>
    </span>
  );
}

function GroupIcon() {
  return (
    <span className="mt-0.5 shrink-0 text-text-dim" title="Group">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="9" cy="8" r="3" />
        <path d="M3.5 19c.6-3.3 2.5-5 5.5-5s4.9 1.7 5.5 5" />
        <circle cx="17.5" cy="7" r="1.75" />
        <path d="M15.7 12.4c.6-.3 1.3-.4 2-.4 2.1 0 3.4 1.2 3.8 3.6" />
      </svg>
    </span>
  );
}

function DeliveryStatus({ status }: { status: string }) {
  const label = status === "played" ? "Played" : status === "read" ? "Read" : status === "delivered" ? "Delivered" : "Sent";
  const cls = status === "read" || status === "played" ? "text-accent" : "text-text-dim";
  return <span className={`mt-0.5 shrink-0 text-xs ${cls}`}>{label}</span>;
}

function formatTime(value: string) {
  if (!value) return "-";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return value;
  return d.toLocaleString();
}
