import { beforeAll, expect, test } from "bun:test";
import { join } from "node:path";
import initOpenCascade from "replicad-opencascadejs/src/replicad_single.js";
import { makeBox, makeCompound, makeSphere, measureVolume, setOC } from "replicad";
import { PREVIEW_LIMITS, angleForSize, meshShape, previewMesh } from "./preview.mjs";

const detail = { tolerance: 0.1, angularTolerance: 0.1 };
const wasm = join(import.meta.dir, "../node_modules/replicad-opencascadejs/src/replicad_single.wasm");
beforeAll(async () => { setOC(await initOpenCascade({ locateFile: () => wasm })); }, 60_000);

// A chip with a grid of 0.4 mm solder balls.
function chip(side) {
  const shapes = [makeBox([0, 0, 1], [side, side, 2])];
  for (let x = 0; x < side; x++) for (let y = 0; y < side; y++) shapes.push(makeSphere(0.2).translate([x + 0.5, y + 0.5, 0.5]));
  return makeCompound(shapes);
}

test("detail follows size", () => {
  expect(angleForSize(60)).toBe(0.1);
  expect(angleForSize(0.4)).toBeGreaterThan(0.6);
  expect(angleForSize(0)).toBeLessThanOrEqual(0.8);
});

test("solder balls stay cheap and exact geometry is untouched", () => {
  const shape = chip(10), volume = measureVolume(shape), bounds = shape.boundingBox.bounds;
  const mesh = previewMesh(shape, detail, PREVIEW_LIMITS.partTriangles, true);
  expect(mesh.triangles.length / 3).toBeLessThan(30_000);
  expect(mesh.triangles.length / 3).toBeGreaterThan(100 * 20);
  expect(mesh.simplified).toBe(false);
  expect(new Set(mesh.faceGroups.map((group) => group.faceId)).size).toBe(shape.faces.length);
  expect(measureVolume(shape)).toBe(volume);
  expect(shape.boundingBox.bounds).toEqual(bounds);
}, 60_000);

test("a coarse preview never reaches exported triangles", () => {
  const used = makeSphere(0.2), fresh = makeSphere(0.2);
  const coarse = previewMesh(used, detail, PREVIEW_LIMITS.partTriangles, true);
  const exported = meshShape(used, detail), reference = meshShape(fresh, detail);
  expect(coarse.triangles.length).toBeLessThan(reference.triangles.length / 5);
  expect(exported.vertices).toEqual(reference.vertices);
  expect(exported.triangles).toEqual(reference.triangles);
});

test("over the limit the preview is simplified, not refused", () => {
  const authored = chip(4);
  const mesh = previewMesh(authored, detail, 3_000, false);
  expect(mesh.simplified).toBe(true);
  expect(mesh.triangles.length / 3).toBeLessThanOrEqual(3_000);
});

test("ordinary shapes keep replicad's exact preview", () => {
  const ours = previewMesh(makeSphere(12), detail, PREVIEW_LIMITS.partTriangles, false), theirs = makeSphere(12).mesh(detail);
  expect(ours.simplified).toBe(false);
  expect(ours.triangles).toEqual(theirs.triangles);
  expect(ours.vertices.length).toBe(theirs.vertices.length);
});
