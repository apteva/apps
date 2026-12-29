import { afterEach, expect, test } from "bun:test";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import EmailCheckerPanel from "./EmailCheckerPanel";

(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
const originalFetch = globalThis.fetch;
const props = { projectId: "test", installId: 7, appName: "email-checker" };
let panel: ReactTestRenderer;

afterEach(async () => {
  await act(async () => panel?.unmount());
  globalThis.fetch = originalFetch;
});

const emailInput = () => panel.root.findByProps({ "aria-label": "Email address" });
const enterEmail = async (value: string) => {
  await act(async () => emailInput().props.onChange({ target: { value } }));
};
const text = () => JSON.stringify(panel.toJSON());

test("one scoped submission, explicit billing choice and stale result removal", async () => {
  const submitted: URLSearchParams[] = [];
  globalThis.fetch = (async (input, init) => {
    const url = new URL(String(input), "https://app.test");
    expect(url.searchParams.get("project_id")).toBe("test");
    expect(url.searchParams.get("install_id")).toBe("7");
    expect(url.searchParams.has("email")).toBe(false);
    if (url.pathname.endsWith("/providers")) {
      return Response.json({ providers: [{ provider: "kickbox", connection_id: 23, default: true }] });
    }
    expect(init?.method).toBe("POST");
    submitted.push(init?.body as URLSearchParams);
    return Response.json({
      email: "one+tag@example.org", syntax_ok: true, reasons: [], routable: true, smtp: { checked: false },
      mailbox_status: "provider_unverified", verdict: "unknown", recommendation: "retry",
      provider: { provider: "kickbox", checked: true, error: "Connection unavailable" },
    });
  }) as typeof fetch;
  await act(async () => { panel = create(<EmailCheckerPanel {...props} />); });
  expect(panel.root.findByType("select").props.value).toBe("local");
  await enterEmail("one+tag@example.org");
  await act(async () => panel.root.findByType("select").props.onChange({ target: { value: "kickbox:23" } }));
  await act(async () => {
    emailInput().props.onKeyDown({ key: "Enter" });
    emailInput().props.onKeyDown({ key: "Enter" });
  });
  expect(submitted).toHaveLength(1);
  expect(Object.fromEntries(submitted[0])).toEqual({ email: "one+tag@example.org", provider: "kickbox", connection_id: "23" });
  expect(text()).toContain("Provider check failed");
  expect(text()).not.toContain("Completed");
  expect(text()).not.toContain("Mail route found");
  await enterEmail("two@example.org");
  expect(text()).not.toContain("Provider check failed");
});

test("switching installations cancels the old request and clears its state", async () => {
  let signal: AbortSignal | undefined;
  let finish!: (response: Response) => void;
  globalThis.fetch = (async (input, init) => {
    if (String(input).includes("/providers")) return Response.json({ providers: [] });
    signal = init?.signal ?? undefined;
    return new Promise<Response>((resolve) => { finish = resolve; });
  }) as typeof fetch;
  await act(async () => { panel = create(<EmailCheckerPanel {...props} />); });
  await enterEmail("one@example.org");
  await act(async () => { emailInput().props.onKeyDown({ key: "Enter" }); });
  expect(signal?.aborted).toBe(false);
  await act(async () => { panel.update(<EmailCheckerPanel {...props} installId={9} />); });
  expect(signal?.aborted).toBe(true);
  await act(async () => finish(Response.json({ email: "one@example.org", verdict: "unknown", smtp: {}, reasons: [] })));
  expect(emailInput().props.value).toBe("");
  expect(text()).not.toContain("one@example.org");
});

test("provider discovery failure leaves local validation available", async () => {
  globalThis.fetch = (async (input, init) => {
    if (String(input).includes("/providers")) return new Response(null, { status: 503 });
    expect((init?.body as URLSearchParams).has("provider")).toBe(false);
    return Response.json({
      email: "user@example.org", syntax_ok: true, reasons: [], mx: ["mx.example.org"],
      verdict: "unknown", mailbox_status: "not_checked", routable: true, smtp: { checked: false },
    });
  }) as typeof fetch;
  await act(async () => { panel = create(<EmailCheckerPanel {...props} />); });
  expect(text()).toContain("Could not load providers");
  await enterEmail("user@example.org");
  await act(async () => panel.root.findByType("button").props.onClick());
  expect(text()).toContain("Mailbox not checked");
  expect(text()).not.toContain("Likely deliverable");
});

test("selected provider defaults to fallback with SMTP and honors explicit opt-out", async () => {
  const submitted: URLSearchParams[] = [];
  globalThis.fetch = (async (input, init) => {
    if (String(input).includes("/providers")) return Response.json({ providers: [{ provider: "kickbox", connection_id: 23, default: true }] });
    submitted.push(init?.body as URLSearchParams);
    return Response.json({
      email: "hello@example.org", syntax_ok: true, reasons: [], routable: true, smtp: { checked: true },
      mailbox_status: "verified", mailbox_verified: true, verdict: "deliverable", confidence: "high", recommendation: "send",
      provider: { provider: "kickbox", checked: false, reason: "fallback_not_needed" },
    });
  }) as typeof fetch;
  await act(async () => { panel = create(<EmailCheckerPanel {...props} />); });
  await enterEmail("hello@example.org");
  await act(async () => panel.root.findByType("select").props.onChange({ target: { value: "kickbox:23" } }));
  const toggles = () => panel.root.findAllByProps({ type: "checkbox" });
  await act(async () => toggles()[0].props.onChange({ target: { checked: true } }));
  expect(toggles()[1].props.checked).toBe(true);
  await act(async () => panel.root.findByType("button").props.onClick());
  expect(submitted[0].get("provider_mode")).toBe("fallback");
  expect(submitted[0].get("smtp")).toBe("true");
  expect(text()).toContain("No fallback needed");
  await act(async () => toggles()[1].props.onChange({ target: { checked: false } }));
  await act(async () => panel.root.findByType("button").props.onClick());
  expect(submitted[1].has("provider_mode")).toBe(false);
  expect(submitted[1].get("provider")).toBe("kickbox");
});
