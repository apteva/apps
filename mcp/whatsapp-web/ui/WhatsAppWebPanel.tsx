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

interface Chat {
  thread_id: string;
  chat_type: "direct" | "group";
  chat_jid: string;
  name: string;
  last_body: string;
  last_direction: "in" | "out";
  last_sender?: string;
  last_at: string;
  messages: number;
  mentions?: number; // mentions of the account in the last 7 days
}

interface MessageRow {
  id: number;
  direction: "in" | "out";
  from: string;
  to: string;
  thread_id: string;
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
const PAGE = 60;

function phaseOf(a: Account): Phase {
  if (a.status === "loading") return "loading";
  if (a.connected && a.logged_in) return "connected";
  if (a.has_qr) return "pairing";
  if (a.status === "connecting" || a.status === "pairing") return "connecting";
  if (a.jid) return "offline";
  return "unpaired";
}

async function getJSON(u: string) {
  const res = await fetch(u, { credentials: "same-origin" });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export default function WhatsAppWebPanel({ projectId }: NativePanelProps) {
  const [account, setAccount] = useState<Account>(EMPTY);
  const [chats, setChats] = useState<Chat[]>([]);
  const [selected, setSelected] = useState("");
  const [thread, setThread] = useState<MessageRow[]>([]);
  const [hasOlder, setHasOlder] = useState(false);
  const [filter, setFilter] = useState<Filter>("");
  const [query, setQuery] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [sendError, setSendError] = useState("");
  const alive = useRef(true);
  const bottomRef = useRef<HTMLDivElement | null>(null);
  const stickToBottom = useRef(true);

  const url = useCallback(
    (path: string) => {
      const sep = path.includes("?") ? "&" : "?";
      return projectId ? `${API}${path}${sep}project_id=${encodeURIComponent(projectId)}` : `${API}${path}`;
    },
    [projectId],
  );

  const loadStatus = useCallback(async () => {
    try {
      const data = await getJSON(url("/status"));
      if (alive.current) setAccount({ ...EMPTY, ...(data.account ?? data) });
    } catch (e) {
      if (alive.current) setError((e as Error).message);
    }
  }, [url]);

  const loadChats = useCallback(async () => {
    try {
      const params = new URLSearchParams({ limit: "300" });
      if (filter) params.set("chat_type", filter);
      if (query.trim()) params.set("q", query.trim());
      const data = await getJSON(url(`/chats?${params}`));
      if (!alive.current) return;
      const list: Chat[] = data.chats ?? [];
      setChats(list);
      setSelected((cur) => (cur && list.some((c) => c.thread_id === cur) ? cur : list[0]?.thread_id ?? ""));
    } catch (e) {
      if (alive.current) setError((e as Error).message);
    }
  }, [url, filter, query]);

  // Newest page of the open thread; older pages are kept when refreshing.
  const loadThread = useCallback(async () => {
    if (!selected) {
      setThread([]);
      return;
    }
    try {
      const data = await getJSON(url(`/messages?chat=${encodeURIComponent(selected)}&limit=${PAGE}`));
      if (!alive.current) return;
      const newest: MessageRow[] = (data.messages ?? []).slice().reverse();
      setThread((cur) => {
        if (!cur.length || cur[0].thread_id !== selected) {
          setHasOlder(newest.length === PAGE);
          return newest;
        }
        const seen = new Set(newest.map((m) => m.id));
        const older = cur.filter((m) => !seen.has(m.id) && m.id < (newest[0]?.id ?? Infinity));
        return [...older, ...newest];
      });
    } catch (e) {
      if (alive.current) setError((e as Error).message);
    }
  }, [url, selected]);

  const loadOlder = async () => {
    if (!thread.length) return;
    stickToBottom.current = false;
    try {
      const data = await getJSON(url(`/messages?chat=${encodeURIComponent(selected)}&limit=${PAGE}&before=${thread[0].id}`));
      const older: MessageRow[] = (data.messages ?? []).slice().reverse();
      setHasOlder(older.length === PAGE);
      setThread((cur) => [...older, ...cur]);
    } catch (e) {
      setError((e as Error).message);
    }
  };

  const send = async () => {
    const body = draft.trim();
    if (!body || !selected || sending) return;
    setSending(true);
    setSendError("");
    try {
      const res = await fetch(url("/send"), {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ to: selected, body }),
      });
      const text = await res.text();
      let data: any = {};
      try {
        data = text ? JSON.parse(text) : {};
      } catch {
        data = { error: text };
      }
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      if (!alive.current) return;
      setDraft("");
      stickToBottom.current = true;
      await loadThread();
      loadChats();
    } catch (e) {
      if (alive.current) setSendError((e as Error).message);
    } finally {
      if (alive.current) setSending(false);
    }
  };

  const phase = phaseOf(account);
  const fastPoll = phase === "pairing" || phase === "connecting" || phase === "loading";

  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
    };
  }, []);

  useEffect(() => {
    loadStatus();
    const id = window.setInterval(loadStatus, fastPoll ? 2000 : 10000);
    return () => window.clearInterval(id);
  }, [loadStatus, fastPoll]);

  useEffect(() => {
    loadChats();
    const id = window.setInterval(loadChats, 8000);
    return () => window.clearInterval(id);
  }, [loadChats]);

  useEffect(() => {
    stickToBottom.current = true;
    setDraft("");
    setSendError("");
    setThread([]);
    loadThread();
    const id = window.setInterval(loadThread, 5000);
    return () => window.clearInterval(id);
  }, [loadThread]);

  useEffect(() => {
    if (stickToBottom.current) bottomRef.current?.scrollIntoView({ block: "end" });
  }, [thread]);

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
      await loadStatus();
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
  const current = chats.find((c) => c.thread_id === selected);
  const showSetup = phase !== "connected" && !chats.length;
  const paneHeight = { height: "calc(100vh - 140px)", minHeight: "420px" };

  return (
    <div className="min-h-full bg-bg text-text">
      <div className="px-4 py-3 border-b border-border flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold">WhatsApp Web</h2>
        <StatusBadge phase={phase} />
        {account.jid ? <span className="text-xs text-text-muted truncate">{name}{account.phone && name !== account.phone ? ` · ${account.phone}` : ""}</span> : null}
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
        <div className="mx-4 mt-3 rounded border border-error/30 bg-error/10 px-3 py-2 text-xs text-error">{error || account.last_error}</div>
      ) : null}

      {phase === "pairing" || phase === "connecting" || showSetup ? (
        <div className="p-4 grid grid-cols-1 lg:grid-cols-3 gap-5">
          <SetupCard phase={phase} account={account} qrSrc={url(`/qr.png?v=${account.qr_version}`)} />
        </div>
      ) : (
        <div className="p-4 grid grid-cols-1 lg:grid-cols-3 gap-4">
          <section className="flex flex-col rounded border border-border min-w-0" style={paneHeight}>
            <div className="p-2 space-y-2 border-b border-border">
              <input
                className="w-full rounded border border-border bg-bg-input px-2 py-1.5 text-xs"
                placeholder="Search chats"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              <div className="flex rounded border border-border text-xs">
                {([["", "All"], ["direct", "Direct"], ["group", "Groups"]] as [Filter, string][]).map(([value, label]) => (
                  <button
                    key={label}
                    className={`flex-1 px-2 py-1 ${filter === value ? "bg-bg-input text-text" : "text-text-muted hover:bg-bg-hover"}`}
                    onClick={() => setFilter(value)}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>
            <div className="flex-1 overflow-y-auto divide-y divide-border">
              {chats.map((c) => (
                <button
                  key={c.thread_id}
                  className={`w-full text-left px-3 py-2 flex items-start gap-2 ${c.thread_id === selected ? "bg-bg-input" : "hover:bg-bg-hover"}`}
                  onClick={() => setSelected(c.thread_id)}
                >
                  <ChatIcon group={c.chat_type === "group"} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 text-xs">
                      <span className="font-medium truncate">{c.name}</span>
                      {c.mentions ? (
                        <span className="shrink-0 rounded bg-accent/10 px-1.5 py-0.5 text-accent" title={`You were mentioned ${c.mentions} time${c.mentions === 1 ? "" : "s"} in the last 7 days`}>
                          @you{c.mentions > 1 ? ` ×${c.mentions}` : ""}
                        </span>
                      ) : null}
                      <span className="ml-auto shrink-0 text-text-dim">{shortTime(c.last_at)}</span>
                    </div>
                    <div className="mt-0.5 text-xs text-text-muted truncate">
                      {c.last_direction === "out" ? "You: " : c.last_sender ? `${c.last_sender}: ` : ""}
                      {c.last_body}
                    </div>
                  </div>
                </button>
              ))}
              {!chats.length ? (
                <div className="px-3 py-8 text-center text-xs text-text-muted">
                  {query || filter ? "No chats match." : "No chats yet. New messages appear here; history arrives when a phone is linked."}
                </div>
              ) : null}
            </div>
          </section>

          <section className="lg:col-span-2 flex flex-col rounded border border-border min-w-0" style={paneHeight}>
            {current ? (
              <>
                <div className="px-3 py-2 border-b border-border flex items-center gap-2">
                  <ChatIcon group={current.chat_type === "group"} />
                  <div className="min-w-0">
                    <div className="text-sm font-semibold truncate">{current.name}</div>
                    <div className="text-xs text-text-dim truncate">
                      {current.chat_type === "group" ? `Group · ${current.chat_jid}` : current.thread_id}
                    </div>
                  </div>
                  <span className="ml-auto text-xs text-text-dim">{current.messages} messages</span>
                </div>
                <div
                  className="flex-1 overflow-y-auto px-3 py-3 space-y-2"
                  onScroll={(e) => {
                    const el = e.currentTarget;
                    stickToBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
                  }}
                >
                  {hasOlder ? (
                    <div className="text-center">
                      <button className={btn} onClick={loadOlder}>
                        Load older messages
                      </button>
                    </div>
                  ) : null}
                  {thread.map((m, i) => {
                    const prev = thread[i - 1];
                    const newDay = !prev || dayKey(prev.occurred_at) !== dayKey(m.occurred_at);
                    const out = m.direction === "out";
                    const showSender = current.chat_type === "group" && !out && (!prev || prev.from !== m.from || prev.direction !== m.direction || newDay);
                    return (
                      <div key={m.id}>
                        {newDay ? <div className="my-2 text-center text-xs text-text-dim">{dayLabel(m.occurred_at)}</div> : null}
                        <div className={`flex ${out ? "justify-end" : "justify-start"}`}>
                          <div className={`max-w-xl rounded px-3 py-2 ${out ? "bg-accent/10" : "bg-bg-card"} ${m.mentions_me ? "border border-accent" : ""}`}>
                            {showSender ? (
                              <div className="mb-0.5 text-xs font-medium text-accent truncate">
                                {m.sender_name || m.from}
                                {m.sender_name ? <span className="ml-1 font-normal text-text-dim">{m.from}</span> : null}
                              </div>
                            ) : null}
                            <div className="text-sm break-words whitespace-pre-wrap">{m.body_text}</div>
                            <div className="mt-0.5 flex justify-end gap-2 text-xs text-text-dim">
                              <span>{clock(m.occurred_at)}</span>
                              {out ? <span className={m.status === "read" || m.status === "played" ? "text-accent" : ""}>{statusLabel(m.status)}</span> : null}
                            </div>
                          </div>
                        </div>
                      </div>
                    );
                  })}
                  <div ref={bottomRef} />
                </div>
                <form
                  className="border-t border-border p-2"
                  onSubmit={(e) => {
                    e.preventDefault();
                    send();
                  }}
                >
                  {sendError ? <div className="mb-2 rounded border border-error/30 bg-error/10 px-2 py-1 text-xs text-red">{sendError}</div> : null}
                  <div className="flex items-end gap-2">
                    <textarea
                      className="flex-1 min-w-0 resize-none rounded border border-border bg-bg-input px-3 py-2 text-sm text-text"
                      rows={Math.min(5, Math.max(1, draft.split("\n").length))}
                      placeholder={account.connected ? "Write a message" : "Connect WhatsApp to reply"}
                      aria-label="Message"
                      value={draft}
                      disabled={!account.connected || sending}
                      onChange={(e) => setDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                          e.preventDefault();
                          send();
                        }
                      }}
                    />
                    <button type="submit" className={btn} disabled={!account.connected || sending || !draft.trim()}>
                      {sending ? "Sending…" : "Send"}
                    </button>
                  </div>
                  <div className="mt-1 text-xs text-text-dim">Enter to send, Shift+Enter for a new line.</div>
                </form>
              </>
            ) : (
              <div className="m-auto text-xs text-text-muted">Select a chat.</div>
            )}
          </section>
        </div>
      )}
    </div>
  );
}

function SetupCard({ phase, account, qrSrc }: { phase: Phase; account: Account; qrSrc: string }) {
  return (
    <section className="space-y-4">
      {phase === "pairing" ? (
        <div className="rounded border border-border bg-bg-card p-3">
          <div className="text-xs uppercase tracking-wide text-text-dim font-medium mb-2">Scan with your phone</div>
          <div className="flex justify-center">
            <div className="rounded bg-white p-3">
              <img key={account.qr_version} src={qrSrc} alt="WhatsApp pairing QR code" className="h-56 w-56" />
            </div>
          </div>
          <ol className="mt-3 space-y-1 text-xs text-text-muted list-decimal list-inside">
            <li>Open WhatsApp on the phone.</li>
            <li>Go to Settings, then Linked devices.</li>
            <li>Tap Link a device and scan this code.</li>
          </ol>
          <p className="mt-2 text-xs text-text-dim">The code refreshes automatically. Recent chat history is imported after linking.</p>
        </div>
      ) : phase === "connecting" ? (
        <div className="rounded border border-border bg-bg-card p-3 text-xs text-text-muted">Connecting to WhatsApp…</div>
      ) : (
        <div className="rounded border border-border bg-bg-card p-3">
          <div className="text-xs uppercase tracking-wide text-text-dim font-medium mb-2">Linked account</div>
          <div className="text-sm font-semibold">{account.phone || "No account linked"}</div>
          <p className="mt-1 text-xs text-text-muted">Link a WhatsApp or WhatsApp Business phone to see its chats and send and receive messages.</p>
        </div>
      )}
      <p className="text-xs text-text-dim">
        Uses WhatsApp's Linked devices feature, not the official WhatsApp Business Platform API. One-to-one chats and groups are recorded; status updates, broadcast lists and channels are ignored.
      </p>
    </section>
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

function ChatIcon({ group }: { group: boolean }) {
  return (
    <span className="mt-0.5 shrink-0 text-text-dim" title={group ? "Group" : "Direct chat"}>
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        {group ? (
          <>
            <circle cx="9" cy="8" r="3" />
            <path d="M3.5 19c.6-3.3 2.5-5 5.5-5s4.9 1.7 5.5 5" />
            <circle cx="17.5" cy="7" r="1.75" />
            <path d="M15.7 12.4c.6-.3 1.3-.4 2-.4 2.1 0 3.4 1.2 3.8 3.6" />
          </>
        ) : (
          <>
            <circle cx="12" cy="8" r="3.5" />
            <path d="M5 20c.8-3.6 3.3-5.5 7-5.5s6.2 1.9 7 5.5" />
          </>
        )}
      </svg>
    </span>
  );
}

function statusLabel(s: string) {
  return s === "played" ? "Played" : s === "read" ? "Read" : s === "delivered" ? "Delivered" : "Sent";
}

function dayKey(v: string) {
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? v : d.toDateString();
}

function dayLabel(v: string) {
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return v;
  const today = new Date();
  const yesterday = new Date(today.getTime() - 86400000);
  if (d.toDateString() === today.toDateString()) return "Today";
  if (d.toDateString() === yesterday.toDateString()) return "Yesterday";
  return d.toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short", year: d.getFullYear() === today.getFullYear() ? undefined : "numeric" });
}

function clock(v: string) {
  const d = new Date(v);
  return Number.isNaN(d.getTime()) ? "" : d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
}

function shortTime(v: string) {
  const d = new Date(v);
  if (Number.isNaN(d.getTime())) return "";
  if (d.toDateString() === new Date().toDateString()) return clock(v);
  return d.toLocaleDateString(undefined, { day: "numeric", month: "short" });
}
