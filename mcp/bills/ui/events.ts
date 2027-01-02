import { useRef, useState, useEffect } from "react";
interface AppEventEnvelope<T = unknown> {
  topic: string;
  app: string;
  project_id: string;
  install_id: number;
  seq: number;
  time: string;
  data: T;
}
export function useAppEvents<T = unknown>(
  app: string,
  projectId: string | undefined | null,
  onEvent: (ev: AppEventEnvelope<T>) => void,
) {
  const handlerRef = useRef(onEvent);
  handlerRef.current = onEvent;
  useEffect(() => {
    if (!app || !projectId) return;
    const handler = (ev: AppEventEnvelope<T>) => handlerRef.current(ev);
    // Cross-bundle multiplexer: the dashboard publishes a shared
    // (app, project) channel pool on window.__aptevaAppEvents. Every
    // panel mounted in the same realm reuses one EventSource per
    // (app, project) instead of opening its own. Without this, a few
    // panels mounted in the agent detail page burn the browser's
    // per-origin HTTP/1.1 connection budget and stuck POSTs follow.
    const bridge = (
      window as unknown as {
        __aptevaAppEvents?: {
          subscribe(
            app: string,
            projectId: string,
            fn: (ev: AppEventEnvelope<T>) => void,
          ): () => void;
        };
      }
    ).__aptevaAppEvents;
    if (bridge) {
      return bridge.subscribe(app, projectId, handler);
    }
    // Fallback: panel running outside the dashboard (or before its
    // hook module loaded). Open an EventSource directly.
    let lastSeq = 0;
    let es: EventSource | null = null;
    let cancelled = false;
    let reconnectTimer: number | null = null;
    const connect = () => {
      if (cancelled) return;
      const url =
        `/api/app-events/${encodeURIComponent(app)}` +
        `?project_id=${encodeURIComponent(projectId)}` +
        (lastSeq > 0 ? `&since=${lastSeq}` : "");
      es = new EventSource(url, { withCredentials: true });
      es.onmessage = (e) => {
        try {
          const ev = JSON.parse(e.data) as AppEventEnvelope<T>;
          if (ev.seq <= lastSeq) return;
          lastSeq = ev.seq;
          handlerRef.current(ev);
        } catch {}
      };
      es.onerror = () => {
        if (es && es.readyState === EventSource.CLOSED) {
          if (reconnectTimer) window.clearTimeout(reconnectTimer);
          reconnectTimer = window.setTimeout(connect, 2000);
        }
      };
    };
    connect();
    return () => {
      cancelled = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      if (es) es.close();
    };
  }, [app, projectId]);
}

// A burst of related money events only needs one card reload.
export function useCard<T>(
  kind: "bill" | "vendor",
  id: number,
  project: string | undefined,
  preview: T | undefined,
) {
  const url =
    "/api/apps/bills/" +
    (kind === "bill" ? "bills/" + id : "vendors/" + id + "/context") +
    "?project_id=" +
    encodeURIComponent(project || "");
  const [state, setState] = useState<{ url: string; value?: T }>();
  const [revision, reload] = useState(0);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useAppEvents<{ id?: number; vendor_id?: number }>(
    "bills",
    preview ? undefined : project,
    (ev) => {
      const affected =
        kind === "vendor" && ev.topic.startsWith("bill.")
          ? ev.data?.vendor_id
          : ev.data?.id;
      if (affected !== id || (kind === "bill" && !ev.topic.startsWith("bill.")))
        return;
      clearTimeout(timer.current);
      timer.current = setTimeout(() => reload((n) => n + 1), 120);
    },
  );
  useEffect(() => () => clearTimeout(timer.current), [url]);
  useEffect(() => {
    if (preview || !project) return;
    const ctrl = new AbortController();
    (async () => {
      const res = await fetch(url, {
        credentials: "same-origin",
        signal: ctrl.signal,
      });
      if (!res.ok) throw Error();
      const data = await res.json();
      if (data?.[kind]?.id !== id) throw Error();
      if (!ctrl.signal.aborted)
        setState({ url, value: kind === "bill" ? data.bill : data });
    })().catch(() => {
      if (!ctrl.signal.aborted) setState({ url });
    });
    return () => ctrl.abort();
  }, [url, kind, id, project, preview, revision]);
  const current = state?.url === url ? state : undefined;
  return {
    value: preview || current?.value,
    missing: !preview && !!current && !current.value,
  };
}
