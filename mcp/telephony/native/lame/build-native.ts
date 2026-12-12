// Rebuild the app-owned libraries from verified upstream source. Run on macOS
// with Xcode command-line tools, Zig, make and Bun; never invoked on install.
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { gzipSync } from "node:zlib";

const version = "3.100";
const sourceURL = `https://downloads.sourceforge.net/project/lame/lame/${version}/lame-${version}.tar.gz`;
const sourceSHA256 = "ddfe36cab873794038ae2c1210557ad34857a4b6bdc515785d1da9e175b1da1e";
const root = new URL(".", import.meta.url).pathname;
const work = await mkdtemp(join(tmpdir(), "telephony-lame-build-"));
const hash = (data: Uint8Array) => createHash("sha256").update(data).digest("hex");
const archive = await readFile(join(root, "lame-3.100.tar.gz"));
if (hash(archive) !== sourceSHA256) throw new Error("Upstream source checksum mismatch");
await writeFile(join(work, "source.tar.gz"), archive);
async function run(args: string[], cwd: string, env?: Record<string, string>) {
  const p = Bun.spawn(args, { cwd, env: { ...process.env, ...env }, stdout: "pipe", stderr: "pipe" });
  const output = Promise.all([new Response(p.stdout).text(), new Response(p.stderr).text()]);
  const code = await p.exited;
  const [out, err] = await output;
  if (code !== 0) throw new Error(`${args[0]} failed (${code})\n${out.slice(-5000)}\n${err.slice(-5000)}`);
}
const platforms = [
  { key: "linux-amd64-gnu", target: "x86_64-linux-gnu.2.17", host: "x86_64-linux-gnu" },
  { key: "linux-arm64-gnu", target: "aarch64-linux-gnu.2.17", host: "aarch64-linux-gnu" },
  { key: "linux-amd64-musl", target: "x86_64-linux-musl", host: "x86_64-linux-musl" },
  { key: "linux-arm64-musl", target: "aarch64-linux-musl", host: "aarch64-linux-musl" },
  { key: "darwin-amd64", arch: "x86_64", host: "x86_64-apple-darwin" },
  { key: "darwin-arm64", arch: "arm64", host: "aarch64-apple-darwin" },
];
console.log(work);
const entries: Record<string, unknown> = {};
for (const platform of platforms) {
  console.log(platform.key);
  const dir = join(work, platform.key);
  await mkdir(dir);
  await run(["tar","-xzf",join(work,"source.tar.gz"),"--strip-components=1"],dir);
  const env = platform.target
    ? { CC: `zig cc -target ${platform.target}`, AR: "zig ar", RANLIB: "zig ranlib", CFLAGS: "-O2 -g0 -DNDEBUG" }
    : { CC: "cc", CFLAGS: `-O2 -g0 -DNDEBUG -arch ${platform.arch}`, LDFLAGS: `-arch ${platform.arch}`, MACOSX_DEPLOYMENT_TARGET: platform.arch === "arm64" ? "11.0" : "10.15" };
  await run(["./configure",`--host=${platform.host}`, "--disable-shared","--enable-static","--with-pic","--disable-nasm","--disable-decoder","--disable-frontend"],dir,env);
  await run(["make","-C","libmp3lame","-j3"],dir,env);
  const archivePath = "libmp3lame/.libs/libmp3lame.a";
  if (platform.target) {
    await run(["zig","cc","-target",platform.target,"-shared","-Wl,-soname,libmp3lame.so.0","-Wl,--whole-archive",archivePath,"-Wl,--no-whole-archive","-lm","-o","library"],dir);
  } else {
    await run(["cc","-arch",platform.arch!,"-dynamiclib","-Wl,-force_load,"+archivePath,"-install_name","@rpath/libmp3lame.0.dylib","-o","library"],dir,env);
  }
  const library=await readFile(join(dir,"library"));
  const compressed = gzipSync(library, { level: 9 });
  const asset = `${platform.key}.gz`;
  await writeFile(join(root, "assets", asset), compressed);
  entries[platform.key] = { asset, sha256: hash(library), compressed_sha256: hash(compressed), bytes: library.length };
  console.log(`${platform.key}: ${library.length} bytes → ${compressed.length} bytes`);
}

await writeFile(join(root, "manifest.json"), JSON.stringify({ schema: "telephony-lame/v1", version, source_url: sourceURL, source_sha256: sourceSHA256, libraries: entries }, null, 2) + "\n");
console.log(`Build directory retained for inspection: ${work}`);
