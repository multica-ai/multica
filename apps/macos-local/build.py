"""Build a standalone arm64 app. Docker and npm are build tools only."""
import hashlib
import platform
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile

native = Path(__file__).resolve().parent
repo = native.parents[1]
if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
    sys.exit("Build on Apple Silicon macOS.")
cache = repo / ".multica/native-cache"
cache.mkdir(parents=True, exist_ok=True)
stage = Path(tempfile.mkdtemp(prefix="mac-build-", dir=cache))
app = stage / "Multica Local.app"
c = app / "Contents"
r = c / "Resources"
(c / "MacOS").mkdir(parents=True)
r.mkdir()
context = tempfile.TemporaryDirectory(prefix="mac-src-")
root = Path(context.name)


def run(*args, **kw):
    subprocess.run(list(map(str, args)), check=True, cwd=root, **kw)


def output(*args):
    return subprocess.check_output(list(map(str, args)), cwd=root, text=True).strip()


def pack(spec):
    return cache / output("npm", "pack", "--ignore-scripts", "--silent", "--pack-destination", cache, spec)


# Export committed dependencies only. The edition-specific route and network
# removals belong in this disposable context, not in the shared server or UI.
with tempfile.TemporaryFile() as archive:
    subprocess.run(["git", "archive", "HEAD", "--", "server", "apps/web",
                    "apps/mobile/patches", "apps/desktop/build/icon.icns", "packages",
                    "Dockerfile.web", ".dockerignore", ".npmrc", "pnpm-lock.yaml",
                    "pnpm-workspace.yaml", "package.json", "turbo.json", "patches",
                    "LICENSE", "NOTICE"], cwd=repo, stdout=archive, check=True)
    archive.seek(0)
    run("tar", "-xf", "-", stdin=archive)
for patch in ("api.patch", "web.patch"):
    # Some personal-edition checkouts already contain the exact overlay.
    applied = subprocess.run(["git", "apply", "--no-index", "--reverse", "--check",
                              native / patch], cwd=root, stderr=subprocess.DEVNULL)
    if applied.returncode != 0:
        run("git", "apply", "--no-index", native / patch)
shutil.copytree(native / "references", root / "macos-local/references")
run("docker", "build", "-f", native / "Dockerfile.services", "--output", f"type=local,dest={stage}/services", ".")
# Build by content ID, without reading a running instance's secrets or
# replacing the image tag used by its Compose deployment.
image_id = stage / "web-image"
run("docker", "build", "--platform", "linux/arm64", "-f", "Dockerfile.web",
    "--build-arg", "NEXT_PUBLIC_MULTICA_PERSONAL=1", "--iidfile", image_id, ".")
for name in ["api", "migrate", "multica"]:
    shutil.copy2(stage / "services" / name, r / name)
shutil.copytree(root / "server/migrations", r / "migrations")
cid = output("docker", "create", image_id.read_text().strip())
try:
    run("docker", "cp", cid + ":/app", r / "web")
finally:
    run("docker", "rm", cid)
modules = r / "web/node_modules/.pnpm"
sharp = next(modules.glob("sharp@*/node_modules/@img"))
for name, ver in [("sharp-darwin-arm64", "0.35.5"), ("sharp-libvips-darwin-arm64", "1.3.4")]:
    dest = sharp / name
    dest.mkdir()
    run("tar", "-xzf", pack(f"@img/{name}@{ver}"), "--strip-components=1", "-C", dest)
    for foreign in modules.glob("@img+" + name.replace("darwin", "linuxmusl") + "@*"):
        (sharp / name.replace("darwin", "linuxmusl")).unlink(missing_ok=True)
        (r / "web/node_modules/@img" / name.replace("darwin", "linuxmusl")).unlink(missing_ok=True)
        shutil.rmtree(foreign)
pg_tar = pack("@embedded-postgres/darwin-arm64@17.12.0-beta.19")
assert hashlib.sha256(pg_tar.read_bytes()).hexdigest() == "5a435d53feed0859e9bb6eac0fef14da83cbd1a14e665a77921de8dd62f2b2ed"
run("tar", "-xzf", pg_tar, "-C", stage)
src = stage / "package/native"
pg = r / "pg"
shutil.copytree(src / "share", pg / "share")
queue = [Path("bin") / n for n in ["postgres", "initdb"]]
queue += [Path("lib/postgresql") / (n + ".dylib") for n in ["plpgsql", "pgcrypto", "pg_trgm", "dict_snowball"]]
seen = set()
while queue:
    item = queue.pop()
    if item in seen:
        continue
    seen.add(item)
    dest = pg / item
    dest.parent.mkdir(exist_ok=True, parents=True)
    run("lipo", src / item, "-thin", "arm64", "-output", dest)
    dest.chmod(0o755)
    for line in output("otool", "-L", dest).splitlines()[1:]:
        lib = line.strip().split(" (", 1)[0]
        if lib.startswith("@rpath/") and (src / "lib" / Path(lib).name).is_file():
            queue.append(Path("lib") / Path(lib).name)
    run("codesign", "-s", "-", "--force", dest)
node = Path(shutil.which("node")).resolve()
shutil.copy2(node, r / "node")
shutil.copy2(node.parents[1] / "LICENSE", r / "Node-LICENSE")
shutil.copy2(stage / "package/LICENSE.md", r / "Embedded-Postgres-LICENSE.md")
for name in ["LICENSE", "NOTICE"]:
    shutil.copy2(root / name, r)
shutil.copy2(root / "apps/desktop/build/icon.icns", r)
shutil.copy2(native / "runtime.mjs", r)
for f in [r/"api", r/"migrate", r/"multica", r/"node", *sharp.glob("*/lib/*.node"), *sharp.glob("*/lib/*.dylib")]:
    run("codesign", "--force", "-s", "-", f)
run("swiftc", "-O", native / "App.swift", native / "ProjectFolder.swift", "-o", c / "MacOS/MulticaLocal")
run("swiftc", "-O", native / "zcode-local.swift", "-o", r / "zcode-local")
with (c / "Info.plist").open("wb") as f:
    plistlib.dump(dict(CFBundleIdentifier="local.multica.personal.mac", CFBundleName="Multica Local",
                       CFBundlePackageType="APPL", CFBundleExecutable="MulticaLocal", CFBundleIconFile="icon.icns",
                       CFBundleVersion="6", CFBundleShortVersionString="1.0.5", NSHighResolutionCapable=True), f)
run("codesign", "--force", "-s", "-", app)
run("codesign", "--verify", "--strict", app)
run(sys.executable, native / "audit.py", app)
for name in ["slack", "lark", "wecom", "dingtalk", "telegram", "billing", "(landing)"]:
    if (r / "web/apps/web/.next/server/app" / name).exists():
        raise RuntimeError(f"unexpected bundled route: {name}")
print(app, flush=True)
