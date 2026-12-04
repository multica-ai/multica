"""Build a standalone arm64 app. Docker and npm are build tools only."""
import argparse
import json
import os
import platform
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile
from urllib.parse import urlsplit, urlunsplit

native = Path(__file__).resolve().parent
repo = native.parents[1]
parser = argparse.ArgumentParser()
parser.add_argument("--web-from", type=Path, help="reuse only the signed personal web assets from a previous local app")
qwen_mode = parser.add_mutually_exclusive_group()
qwen_mode.add_argument("--qwen-relay", action="store_true", help="pin the currently selected custom Anthropic model in a separate local app")
qwen_mode.add_argument("--qwen-upgrade", type=Path, metavar="PIN", help="keep the installed app identity and use a previously verified Qwen pin")
args = parser.parse_args()
if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
    sys.exit("Build on Apple Silicon macOS.")
cache = repo / ".multica/native-cache"
cache.mkdir(parents=True, exist_ok=True)
stage = Path(tempfile.mkdtemp(prefix="mac-build-", dir=cache))
name = "Multica Local Qwen" if args.qwen_relay else "Multica Local"
app = stage / f"{name}.app"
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


if args.web_from:
    previous = args.web_from.resolve(strict=True)
    run("codesign", "--verify", "--strict", previous)
    with (previous / "Contents/Info.plist").open("rb") as source:
        if plistlib.load(source)["CFBundleIdentifier"] != "local.multica.personal.mac":
            raise ValueError("Expected a Multica Local application")
    run("/bin/cp", "-cR", previous / "Contents/Resources/web", r / "web")
else:
    # Dockerfile.web selects the personal routes and analytics entrypoint.
    # Copy working-tree bytes of tracked web inputs, never .env or build caches.
    files = subprocess.check_output([
        "git", "ls-files", "-z", "--", "apps/web", "apps/mobile/patches", "packages",
        "Dockerfile.web", ".dockerignore", ".npmrc", "pnpm-lock.yaml", "pnpm-workspace.yaml",
        "package.json", "turbo.json", "patches", "LICENSE", "NOTICE",
    ], cwd=repo)
    for name in os.fsdecode(files).split("\0"):
        if name and (repo / name).is_file():
            dest = root / name
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(repo / name, dest)
    image_id = stage / "web-image"
    run("docker", "build", "--platform", "linux/arm64", "-f", "Dockerfile.web",
        "--build-arg", "NEXT_PUBLIC_MULTICA_PERSONAL=1", "--iidfile", image_id, ".")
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
backend = Path(output(sys.executable, native / "sqlite/stage.py").splitlines()[-1])
shutil.copy2(backend / "api", r / "api")
env = {**os.environ, "CGO_ENABLED": "0", "GOARCH": "arm64", "GOOS": "darwin"}
subprocess.run(["go", "build", "-tags", "personal", "-trimpath", "-ldflags=-s -w", "-o",
                r / "multica", "./cmd/multica"], cwd=repo / "server", env=env, check=True)
node = Path(shutil.which("node")).resolve()
shutil.copy2(node, r / "node")
shutil.copy2(node.parents[1] / "LICENSE", r / "Node-LICENSE")
sqlite_module = subprocess.check_output(["go", "list", "-m", "-f", "{{.Dir}}", "modernc.org/sqlite"], cwd=repo / "server", text=True).strip()
shutil.copy2(Path(sqlite_module) / "LICENSE", r / "SQLite-driver-LICENSE")
for legal in ["LICENSE", "NOTICE"]:
    shutil.copy2(repo / legal, r)
shutil.copy2(repo / "apps/desktop/build/icon.icns", r)
shutil.copy2(native / "runtime.mjs", r)
for file in ("qwen-isolation.mjs", "qwen-relay.mjs", "qwen-bridge.mjs", "qwen-client.mjs"):
    shutil.copy2(native / file, r)
if args.qwen_upgrade:
    pin = json.loads(args.qwen_upgrade.read_text())
    if set(pin) != {"selection", "endpoint"} or not all(isinstance(value, str) for value in pin.values()):
        sys.exit("The Qwen pin must contain only the model selection and endpoint.")
    (r / "qwen-relay-pin.json").write_text(json.dumps(pin))
    shutil.copy2(native / "qwen-local", r)
    (r / "qwen-local").chmod(0o755)
if args.qwen_relay:
    settings = json.loads((Path.home() / ".qwen/settings.json").read_text())
    selection = settings["model"]["name"]
    provider_id, _, model = selection.partition("/")
    provider = settings.get("providers", {}).get(provider_id, {})
    url = urlsplit(provider.get("baseUrl", ""))
    if (not provider_id.startswith("custom-") or not model or "/" in model or provider.get("protocol") != "anthropic"
            or not any(entry.get("model") == model for entry in provider.get("models", []))
            or url.scheme != "https" or not url.hostname or url.username or url.password or url.query or url.fragment):
        sys.exit("Qwen relay requires an explicit custom Anthropic model with a fixed HTTPS service.")
    endpoint = urlunsplit((url.scheme, url.netloc, url.path.rstrip("/") + "/v1/messages", "", ""))
    # Seal only routing information. The launcher reads the key at runtime.
    (r / "qwen-relay-pin.json").write_text(json.dumps({"selection": selection, "endpoint": endpoint}))
sharp = next((r / "web/node_modules/.pnpm").glob("sharp@*/node_modules/@img"))
for f in [r/"api", r/"multica", r/"node", *sharp.glob("*/lib/*.node"), *sharp.glob("*/lib/*.dylib")]:
    run("codesign", "--force", "-s", "-", f)
run("swiftc", "-O", native / "App.swift", native / "ProjectFolder.swift", "-o", c / "MacOS/MulticaLocal")
run("swiftc", "-O", native / "zcode-local.swift", "-o", r / "zcode-local")
with (c / "Info.plist").open("wb") as f:
    bundle_id = "local.multica.personal.mac.qwen" if args.qwen_relay else "local.multica.personal.mac"
    plistlib.dump(dict(CFBundleIdentifier=bundle_id, CFBundleName=name, MulticaQwenUpgrade=bool(args.qwen_upgrade),
                       CFBundlePackageType="APPL", CFBundleExecutable="MulticaLocal", CFBundleIconFile="icon.icns",
                       CFBundleVersion="14" if args.qwen_upgrade else "12",
                       CFBundleShortVersionString="1.0.13" if args.qwen_upgrade else "1.0.11",
                       NSHighResolutionCapable=True), f)
run("codesign", "--force", "-s", "-", app)
run("codesign", "--verify", "--strict", app)
run(sys.executable, native / "audit.py", app)
for name in ["slack", "lark", "wecom", "dingtalk", "telegram", "billing", "(landing)"]:
    if (r / "web/apps/web/.next/server/app" / name).exists():
        raise RuntimeError(f"unexpected bundled route: {name}")
print(app, flush=True)
