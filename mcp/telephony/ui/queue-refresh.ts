// One request per resource at a time. A slow report must never delay live
// callers. Reopening the tab or saving a queue invalidates old responses.
export function pollQueueResource(
  refresh: (signal: AbortSignal) => Promise<void>,
  delay: number,
  visibility: Pick<Document, "hidden" | "addEventListener" | "removeEventListener"> = document,
) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let active: AbortController | undefined;
  let stopped = false;
  const start = async () => {
    if (stopped || visibility.hidden || active) return;
    const request = new AbortController();
    active = request;
    try {
      await refresh(request.signal);
    } finally {
      if (active === request) {
        active = undefined;
        if (!stopped && !visibility.hidden) timer = setTimeout(start, delay);
      }
    }
  };
  const cancel = () => {
    clearTimeout(timer);
    active?.abort();
    active = undefined;
  };
  const change = () => {
    cancel();
    if (!visibility.hidden) void start();
  };
  visibility.addEventListener("visibilitychange", change);
  void start();
  return () => {
    stopped = true;
    visibility.removeEventListener("visibilitychange", change);
    cancel();
  };
}
