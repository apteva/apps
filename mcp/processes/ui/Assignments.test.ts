import { expect, test } from "bun:test";
import { parameterChanges } from "./Assignments";

test("parameterChanges sends null for keys the form removed", () => {
  expect(parameterChanges({ brand: "Old", topic: "x" }, { topic: "y" })).toEqual({ topic: "y", brand: null });
  expect(parameterChanges(undefined, { topic: "y" })).toEqual({ topic: "y" });
  expect(parameterChanges({ topic: "x" }, { topic: "x", lang: "fr" })).toEqual({ topic: "x", lang: "fr" });
});
