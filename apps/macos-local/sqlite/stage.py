"""Create the SQLite-only native backend source tree and compile it."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from ports import apply


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--development", action="store_true")
    parser.add_argument("--source-only", action="store_true")
    args = parser.parse_args()
    native = Path(__file__).resolve().parent
    repo = native.parents[2]
    cache = repo / ".multica/native-cache"
    stage = Path(tempfile.mkdtemp(prefix="sqlite-build-", dir=cache))
    source = stage / "server"
    shutil.copytree(repo / "server", source,
                    ignore=shutil.ignore_patterns("bin", "tmp", "*.test"))
    shutil.copytree(native.parent / "references",
                    source / "internal/service/builtin_skills/multica-platform/references", dirs_exist_ok=True)
    apply(source)
    inputs = stage / "input.json"
    translations = stage / "translations.json"
    with inputs.open("w") as output:
        subprocess.run(["go", "run", native / "overlay.go", "extract", source],
                        stdout=output, cwd=repo, check=True)
    subprocess.run([sys.executable, native / "compile.py", inputs, translations,
                    "--schema", source / "internal/sqlitepool/schema.sql"],
                    cwd=repo, check=True)
    errors = json.loads(translations.with_suffix(".errors.json").read_text())
    if errors and not args.development:
        raise RuntimeError("SQL ports are incomplete; inspect " + str(translations.with_suffix(".errors.json")))
    subprocess.run(["go", "run", native / "overlay.go", "apply", source, translations],
                    cwd=repo, check=True)
    backfill = source / "internal/taskusagebackfill/backfill.go"
    backfill.write_text(backfill.read_text().replace("conn *pgx.Conn", "conn *pgxpool.Conn"))
    for filename in ("store.go", "collector.go"):
        telemetry = source / "internal/selfhosttelemetry" / filename
        telemetry.write_text(telemetry.read_text().replace(
            "*pgx.Conn", "interface { Begin(context.Context) (pgx.Tx, error) }"))
    if not args.source_only:
        env = {**os.environ, "CGO_ENABLED": "0", "GOOS": "darwin", "GOARCH": "arm64"}
        subprocess.run(["go", "build", "-tags", "personal", "-trimpath",
                        "-ldflags=-s -w", "-o", stage / "api", "./cmd/server"],
                        cwd=source, env=env, check=True)
    print(stage, flush=True)


if __name__ == "__main__":
    main()
