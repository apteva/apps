import { afterEach, test, expect } from "bun:test";
import { act } from "react";
import { create, type ReactTestRenderer } from "react-test-renderer";
import { Inventory, type InventoryTab } from "./Inventory";
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let view: ReactTestRenderer;
afterEach(async () => {
  await act(async () => view?.unmount());
});
async function mount(tab: InventoryTab, data: Record<string, unknown>) {
  const calls: string[] = [];
  const opens: string[] = [];
  await act(async () => {
    view = create(
      <Inventory
        tab={tab}
        brands={[]}
        open={(id) => opens.push(id)}
        refresh={async () => {}}
        action={async (name) => {
          calls.push(name);
          if (name === "content_catalog_destinations_list")
            return { destinations: [{ id: "d", name: "Channel", brands: [] }] };
          return data;
        }}
      />,
    );
  });
  return { calls, opens };
}
test("distribution distinguishes reported evidence and unknown coverage", async () => {
  const { opens } = await mount("distribution", {
    assets: [
      {
        id: "a",
        name: "Clip",
        cells: { d: { state: "reported", post_ids: ["p"] } },
      },
      {
        id: "b",
        name: "Trailer",
        cells: { d: { state: "unknown", post_ids: [] } },
      },
    ],
    destinations: [{ id: "d", name: "Channel", complete: 0 }],
  });
  expect(JSON.stringify(view.toJSON())).toContain("Limited coverage");
  expect(JSON.stringify(view.toJSON())).toContain("unknown");
  const button = view.root
    .findAllByType("button")
    .find((b) =>
      b.findAllByType("span").some((s) => s.children.includes("Reported")),
    );
  await act(async () => button!.props.onClick());
  expect(opens).toEqual(["p"]);
});
test("Social is optional and opening settings never starts sync", async () => {
  const { calls } = await mount("integrations", { installations: [] });
  expect(JSON.stringify(view.toJSON())).toContain("Bind a Social installation");
  expect(calls).toEqual([
    "content_catalog_destinations_list",
    "content_catalog_integrations_discover",
  ]);
});
test("unlinked publications can be opened and purchased offers use minor units", async () => {
  const { opens } = await mount("publications", {
    posts: [
      {
        id: "p",
        destination_id: "d",
        title: "Tutorial",
        status: "provider_reported_published",
        asset_ids: [],
        details: {
          stage: "published",
          offers: [
            {
              price_minor: 1299,
              currency: "USD",
              offer_type: "individual_purchase",
              status: "active",
            },
          ],
        },
      },
    ],
  });
  expect(JSON.stringify(view.toJSON())).toMatch(/12[.,]99/);
  await act(async () =>
    view.root
      .findAllByType("button")
      .find((b) => b.children.includes("Tutorial"))!
      .props.onClick(),
  );
  expect(opens).toEqual(["p"]);
});
