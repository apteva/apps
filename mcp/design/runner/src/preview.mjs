// Preview tessellation with bounded memory.
//
// The WASM heap never shrinks, so peak memory is decided by the largest amount
// of kernel data alive at once. Everything here therefore frees kernel objects
// explicitly (replicad's own mesh() leaves one object per node, normal and
// triangle to the garbage collector) and works on small batches of faces.
import { closeSync, openSync, writeSync } from "node:fs";
import { getOC } from "replicad";

export const PREVIEW_LIMITS = {
  partTriangles: 150_000, // simplify a part above this
  fileTriangles: 600_000, // shared between parts by face count
  hardTriangles: 1_500_000, // refuse a preview above this
};
const FACE_BATCH = 128;
// Above this many faces a part is never tried at full detail first.
const ADAPTIVE_FACES = 2_000;
const HASH_MAX = 2147483647;
const DETAIL_STEPS = [1, 2, 4, 8];
// Curve deviation aimed for, as an absolute distance.
const VISUAL_DEVIATION_MM = 0.0125;
const MAX_ANGLE = 0.8;

export class PreviewTooLarge extends Error {}

// Angle between curve segments for something of this size (bounding-box
// diagonal). 0.1 rad on large faces, up to MAX_ANGLE on sub-millimetre ones.
export function angleForSize(size, base = 0.1) {
  const radius = Math.max(size / 2, 1e-6);
  const angle = 2 * Math.acos(Math.max(0, 1 - VISUAL_DEVIATION_MM / radius));
  return Math.min(MAX_ANGLE, Math.max(base, angle));
}

// Same faces in the same order as replicad's shape.faces, so face indices stay
// valid for exact measurements.
function listFaces(shape) {
  const oc = getOC(), kinds = oc.TopAbs_ShapeEnum;
  const explorer = new oc.TopExp_Explorer_2(shape.wrapped, kinds.TopAbs_FACE, kinds.TopAbs_SHAPE);
  const seen = new Set(), faces = [];
  try {
    for (; explorer.More(); explorer.Next()) {
      const item = explorer.Current();
      const hash = item.HashCode(HASH_MAX);
      if (seen.has(hash)) continue;
      seen.add(hash);
      faces.push(oc.TopoDS.Face_1(item));
    }
  } finally { explorer.delete(); }
  return faces;
}

function tessellate(wrapped, tolerance, angle) {
  const mesher = new (getOC().BRepMesh_IncrementalMesh_2)(wrapped, tolerance, false, angle, false);
  mesher.delete();
}

export function clearTessellation(shape) { getOC().BRepTools.Clean(shape.wrapped, true); }

function triangulationOf(face, use) {
  const oc = getOC(), location = new oc.TopLoc_Location_1();
  const handle = oc.BRep_Tool.Triangulation(face, location, 0);
  try { return handle.IsNull() ? undefined : use(handle.get(), handle, location); }
  finally { handle.delete(); location.delete(); }
}

function faceSize(face) {
  const oc = getOC(), box = new oc.Bnd_Box_1();
  try {
    oc.BRepBndLib.Add(face, box, false);
    if (box.IsVoid()) return 0;
    const low = box.CornerMin(), high = box.CornerMax();
    const size = Math.hypot(high.X() - low.X(), high.Y() - low.Y(), high.Z() - low.Z());
    low.delete(); high.delete();
    return size;
  } finally { box.delete(); }
}

function compoundOf(faces) {
  const oc = getOC(), builder = new oc.TopoDS_Builder(), compound = new oc.TopoDS_Compound();
  builder.MakeCompound(compound);
  for (const face of faces) builder.Add(compound, face);
  builder.delete();
  return compound;
}

// Tessellate small faces first: neighbours then reuse the coarse shared edges.
// Returns the triangle count, or -1 as soon as it passes the limit.
function tessellateAdaptive(faces, sizes, order, { tolerance, angularTolerance }, step, limit) {
  let triangles = 0;
  for (let start = 0; start < order.length;) {
    const angle = Math.min(1.5, angleForSize(sizes[order[start]], angularTolerance) * step);
    const batch = [];
    // One detail level per batch, taken from its smallest (first) face.
    const floor = sizes[order[start]];
    while (start < order.length && batch.length < FACE_BATCH && sizes[order[start]] <= floor * 1.25 + 1e-6) batch.push(faces[order[start++]]);
    const compound = compoundOf(batch);
    try { tessellate(compound, tolerance * step, angle); } finally { compound.delete(); }
    for (const face of batch) triangles += triangulationOf(face, (t) => t.NbTriangles()) || 0;
    if (triangles > limit) return -1;
  }
  return triangles;
}

const round = (value, scale) => Math.round(value * scale) / scale;

function extract(faces, compact) {
  const oc = getOC();
  const triangles = [], vertices = [], normals = [], faceGroups = [];
  faces.forEach((face, faceId) => triangulationOf(face, (mesh, handle, location) => {
    const offset = vertices.length / 3, start = triangles.length;
    const nodes = mesh.NbNodes(), count = mesh.NbTriangles();
    const placement = location.Transformation(), m = [];
    for (let r = 1; r <= 3; r++) for (let c = 1; c <= 4; c++) m.push(placement.Value(r, c));
    placement.delete();
    const place = (target, x, y, z, w, scale) => {
      for (let r = 0; r < 12; r += 4) {
        const value = m[r] * x + m[r + 1] * y + m[r + 2] * z + m[r + 3] * w;
        target.push(compact ? round(value, scale) : value);
      }
    };
    for (let i = 1; i <= nodes; i++) {
      const p = mesh.Node(i);
      place(vertices, p.X(), p.Y(), p.Z(), 1, 1e5);
      p.delete();
    }
    const directions = new oc.TColgp_Array1OfDir_2(1, nodes), connect = new oc.Poly_Connect_2(handle);
    oc.StdPrs_ToolTriangulatedShape.Normal(face, connect, directions);
    for (let i = 1; i <= nodes; i++) {
      const d = directions.Value(i);
      place(normals, d.X(), d.Y(), d.Z(), 0, 1e4);
      d.delete();
    }
    connect.delete(); directions.delete();
    const reversed = face.Orientation_1() === oc.TopAbs_Orientation.TopAbs_REVERSED;
    for (let i = 1; i <= count; i++) {
      const t = mesh.Triangle(i), a = t.Value(1), b = t.Value(2), c = t.Value(3);
      triangles.push((reversed ? b : a) - 1 + offset, (reversed ? a : b) - 1 + offset, c - 1 + offset);
      t.delete();
    }
    faceGroups.push({ start, count: count * 3, faceId });
  }));
  return { triangles, vertices, normals, faceGroups };
}

// Fixed detail, no simplification: used for printable parts and keep-outs.
export function meshShape(shape, { tolerance, angularTolerance }) {
  const faces = listFaces(shape);
  try {
    tessellate(shape.wrapped, tolerance, angularTolerance);
    return extract(faces, false);
  } finally { for (const face of faces) face.delete(); }
}

export function faceCount(shape) {
  const faces = listFaces(shape);
  for (const face of faces) face.delete();
  return faces.length;
}

// Preview of one visual. Imported and very detailed shapes get size-matched
// detail; other shapes keep the fixed detail unless they pass the limit.
export function previewMesh(shape, detail, limit, imported) {
  const faces = listFaces(shape);
  try {
    if (!imported && faces.length <= ADAPTIVE_FACES) {
      tessellate(shape.wrapped, detail.tolerance, detail.angularTolerance);
      let count = 0;
      for (const face of faces) count += triangulationOf(face, (t) => t.NbTriangles()) || 0;
      if (count <= limit) return { ...extract(faces, false), simplified: false };
      clearTessellation(shape);
    }
    const sizes = faces.map(faceSize);
    const order = faces.map((_, index) => index).sort((a, b) => sizes[a] - sizes[b]);
    // Coarse triangles are cached on the shape itself. Always clear them, or a
    // later STL export or bounding box of the same shape would reuse them.
    try {
      for (const step of DETAIL_STEPS) {
        const last = step === DETAIL_STEPS.at(-1);
        const count = tessellateAdaptive(faces, sizes, order, detail, step, last ? PREVIEW_LIMITS.hardTriangles : limit);
        if (count >= 0) return { ...extract(faces, true), simplified: step > 1 || !imported };
        clearTessellation(shape);
      }
    } finally { clearTessellation(shape); }
    throw new PreviewTooLarge(`more than ${PREVIEW_LIMITS.hardTriangles} triangles at the lowest detail`);
  } finally { for (const face of faces) face.delete(); }
}

// Writes {"parts":[...],"keepouts":[...]} one entry at a time.
export class PreviewWriter {
  constructor(path) {
    this.file = openSync(path, "w", 0o600);
    this.vertices = this.triangles = 0;
    this.first = true;
    this.write('{"parts":[');
  }
  write(text) {
    const bytes = Buffer.from(text);
    for (let at = 0; at < bytes.length;) at += writeSync(this.file, bytes, at);
  }
  add(entry) {
    this.write((this.first ? "" : ",") + JSON.stringify(entry));
    this.first = false;
  }
  addPart(part) {
    this.vertices += part.vertices.length / 3;
    this.triangles += part.triangles.length / 3;
    this.add(part);
  }
  startKeepouts() { this.write('],"keepouts":['); this.first = true; }
  close() {
    this.write(`],"vertex_count":${this.vertices},"triangle_count":${this.triangles}}`);
    closeSync(this.file);
  }
}
