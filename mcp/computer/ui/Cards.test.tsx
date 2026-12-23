import { afterEach, expect, mock, test } from "bun:test";
import React from "react";
import { act, create } from "react-test-renderer";
const Container = ({ children, ...props }: any) => <div {...props}>{children}</div>;
mock.module("@apteva/ui-kit", () => ({ Card: Container, AppCardHeader: Container, CardHeader: Container, StatusDot: Container, StatusPill: Container, DataList: Container }));
const { default: BrowserCard } = await import("./BrowserCard");
const { default: TimelineCard } = await import("./TimelineCard");
(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;
const originalFetch = globalThis.fetch, originalWindow = (globalThis as any).window;
let root: ReturnType<typeof create> | undefined;
afterEach(async () => { if (root) await act(async () => root!.unmount()); root = undefined; globalThis.fetch = originalFetch; (globalThis as any).window = originalWindow; });
let requests: string[];
async function render(element: React.ReactElement, respond: () => Response) {
  requests = [];
  (globalThis as any).window = { location: { origin: "https://host.example" } };
  globalThis.fetch = (async (input: any) => { requests.push(String(input)); return respond(); }) as typeof fetch;
  await act(async () => { root = create(element); });
}
const header = () => root!.root.findAll(n => n.type === "div" && n.props.title)[0].props;

test("a missing session is never shown as an active example page", async () => {
  await render(<BrowserCard session_id="br_gone" projectId="p1" installId={72} />, () => Response.json({ error: "session not found" }, { status: 404 }));
  expect(header().title).toBe("Session unavailable");
  expect(header().status.label).toBe("unavailable");
  expect(JSON.stringify(root!.toJSON())).not.toContain("example.com");
  expect(requests[0]).toContain("install_id=72");
  expect(header().action.href).toContain("project_id=p1");
});

test("a phone session card names the phone", async () => {
  await render(<BrowserCard session_id="br_phone" />, () => Response.json({ session: { session_id: "br_phone", backend: "mobile", current_url: "", status: "active", target: { kind: "mobile", device_id: "android:R5G" } } }));
  expect(header()).toMatchObject({ title: "Phone R5G", subtitle: "Mobile devices", status: { label: "active" } });
});

test("a timeline that failed to load does not claim no pages were visited", async () => {
  await render(<TimelineCard session_id="br_one" projectId="p1" installId={72} />, () => Response.json({}, { status: 500 }));
  expect(header().subtitle).toBe("Timeline unavailable");
  expect(requests[0]).toContain("install_id=72");
});
