import {expect, test} from "bun:test";
import {shippedBundles, verifyPanelBundle} from "./verify-bundle";

test("shipped panel and widgets use the dashboard's production JSX exports", async () => {
  for (const name of shippedBundles) {
    const shipped = await Bun.file(new URL(`./${name}`, import.meta.url)).text();
    expect(() => verifyPanelBundle(shipped)).not.toThrow();
  }
});

test("panel verification rejects the development JSX import that crashed v0.6.3", () => {
  expect(() => verifyPanelBundle('import{jsxDEV as M}from"react/jsx-dev-runtime";')).toThrow("development JSX");
});
