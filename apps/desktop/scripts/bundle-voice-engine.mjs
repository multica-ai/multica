#!/usr/bin/env node
// Copies the on-device speech engine (sherpa-onnx's native addon and the
// ONNX Runtime libraries next to it) for one platform/arch into
// apps/desktop/resources/voice-engine/, where the voice worker loads it from
// (`asarUnpack: resources/**` keeps it on disk in packaged builds).
//
// The files come from sherpa-onnx's per-platform npm package. pnpm only
// installs the host's, so a cross-arch package build (`--x64 --arm64` on one
// runner) fetches the other one with `npm pack` at the version pinned by the
// `sherpa-onnx-node` devDependency.
//
// Graceful in dev: if the engine can't be staged, voice input reports itself
// unavailable and everything else works. `--required` (package builds) makes
// a failure fatal so a release never ships without it.

import { execFileSync } from "node:child_process";
import { copyFile, mkdir, mkdtemp, readdir, readFile, rm } from "node:fs/promises";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const desktopRoot = resolve(here, "..");
const destDir = join(desktopRoot, "resources", "voice-engine");
const NATIVE_FILE = /\.(node|dylib|dll|so(\.\d+)*)$/;
const SUPPORTED = new Set(["darwin-x64", "darwin-arm64", "win-x64", "win-arm64", "linux-x64", "linux-arm64"]);


function argValue(flag, fallback) {
  const index = process.argv.indexOf(flag);
  return index === -1 ? fallback : process.argv[index + 1];
}

const platform = argValue("--target-platform", process.platform);
const arch = argValue("--target-arch", process.arch);
const required = process.argv.includes("--required");
const target = `${platform === "win32" ? "win" : platform}-${arch}`;
const pkg = `sherpa-onnx-${target}`;

async function installedPackageDir(version) {
  const require = createRequire(join(desktopRoot, "package.json"));
  const searchFrom = [desktopRoot, dirname(require.resolve("sherpa-onnx-node/package.json"))];
  for (const base of searchFrom) {
    try {
      const manifest = createRequire(join(base, "package.json")).resolve(`${pkg}/package.json`);
      const { version: found } = JSON.parse(await readFile(manifest, "utf8"));
      if (found === version) return dirname(manifest);
    } catch {
      // Not installed for this platform; fetch it below.
    }
  }
  return null;
}

async function fetchedPackageDir(version) {
  const scratch = await mkdtemp(join(tmpdir(), "voice-engine-"));
  const npm = process.platform === "win32" ? "npm.cmd" : "npm";
  const tarball = execFileSync(npm, ["pack", `${pkg}@${version}`, "--silent", "--pack-destination", scratch], {
    encoding: "utf8",
    shell: process.platform === "win32",
  })
    .trim()
    .split("\n")
    .pop();
  execFileSync("tar", ["-xzf", join(scratch, tarball), "-C", scratch]);
  return join(scratch, "package");
}

async function main() {
  if (!SUPPORTED.has(target)) throw new Error(`no speech engine for ${target}`);
  const require = createRequire(join(desktopRoot, "package.json"));
  const { version } = JSON.parse(await readFile(require.resolve("sherpa-onnx-node/package.json"), "utf8"));
  const sourceDir = (await installedPackageDir(version)) ?? (await fetchedPackageDir(version));
  const files = (await readdir(sourceDir)).filter((name) => NATIVE_FILE.test(name));
  if (!files.includes("sherpa-onnx.node")) throw new Error(`${pkg}@${version} has no sherpa-onnx.node`);
  await rm(destDir, { recursive: true, force: true });
  await mkdir(destDir, { recursive: true });
  for (const name of files) await copyFile(join(sourceDir, name), join(destDir, name));
  console.log(`[bundle-voice-engine] ${pkg}@${version} → resources/voice-engine (${files.length} files)`);
}

main().catch(async (err) => {
  await rm(destDir, { recursive: true, force: true });
  const message = `[bundle-voice-engine] ${err instanceof Error ? err.message : String(err)}`;
  if (required) {
    console.error(message);
    process.exit(1);
  }
  console.warn(`${message} — voice input will be unavailable in this build.`);
});
