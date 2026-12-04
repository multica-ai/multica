"""Verify and convert an offline standalone database without modifying the source."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time


def manifest(folder):
    result = {}
    for f in sorted(folder.rglob("*")):
        if f.is_symlink():
            raise ValueError("Refusing external links in the legacy data")
        if f.is_file():
            with f.open("rb") as stream:
                h = hashlib.sha256()
                for block in iter(lambda: stream.read(1024 * 1024), b""):
                    h.update(block)
            result[str(f.relative_to(folder))] = h.hexdigest()
    return result


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("source", type=Path)
    ap.add_argument("destination", type=Path, help="new private directory, must not exist")
    ap.add_argument("--legacy-app", type=Path, default=Path("/Applications/Multica Local.app"))
    args = ap.parse_args()
    os.umask(0o077)
    source, dest = args.source.resolve(), args.destination.resolve()
    if source == dest or source in dest.parents:
        raise ValueError("Destination must not be inside source")
    cluster = source / "database"
    if (cluster / "postmaster.pid").exists():
        raise RuntimeError("Quit the legacy application normally before migration")
    if not (cluster / "PG_VERSION").is_file() or not (source / "instance.json").is_file():
        raise ValueError("Not a legacy standalone database")
    dest.mkdir(mode=0o700)
    repo = Path(__file__).resolve().parents[3]
    with tempfile.TemporaryDirectory(dir=dest.parent, prefix=".legacy-") as temp, \
         tempfile.TemporaryDirectory(dir="/tmp", prefix="multica-socket-") as s:
        work = Path(temp)
        original = manifest(cluster)
        attachments = manifest(source / "uploads")
        subprocess.run(["/bin/cp", "-cR", cluster, work / "database"], check=True)
        if original != manifest(work / "database") or (cluster / "postmaster.pid").exists():
            raise RuntimeError("Legacy database changed while taking the snapshot")
        shutil.copy2(source / "instance.json", work / "instance.json")
        if (source / "uploads").exists():
            subprocess.run(["/bin/cp", "-cR", source / "uploads", work / "uploads"], check=True)
        if attachments != manifest(work / "uploads"):
            raise RuntimeError("Copied attachment bytes differ")
        hba = work / "local.hba"
        hba.write_text("local all multica trust\n")
        bin_dir = args.legacy_app / "Contents/Resources/pg/bin"
        env = {**os.environ, "CGO_ENABLED": "0", "GOARCH": "arm64"}
        subprocess.run(["go", "build", "-tags", "personal", "-trimpath", "-o", work / "import", "./cmd/nativeimport"],
                       cwd=repo / "server", env=env, check=True)
        with (work / "postgres.log").open("wb") as log:
            proc = subprocess.Popen([bin_dir / "postgres", "-D", work / "database", "-h", "", "-k", s,
                                     "-p", "5432", "-c", f"hba_file={hba}", "-c", "autovacuum=off",
                                     "-c", "default_transaction_read_only=on"], stdout=log, stderr=log)
            try:
                for _ in range(200):
                    if proc.poll() is not None:
                        raise RuntimeError("Legacy snapshot server failed to start")
                    pidfile = work / "database/postmaster.pid"
                    if pidfile.exists() and "ready" in pidfile.read_text():
                        break
                    time.sleep(0.05)
                else:
                    raise RuntimeError("Legacy snapshot server startup timed out")
                subprocess.run([work / "import", s, work / "workspace.sqlite"], check=True)
            finally:
                proc.terminate()
                proc.wait(timeout=30)
        if original != manifest(cluster) or attachments != manifest(source / "uploads") or \
                (source / "instance.json").read_bytes() != (work / "instance.json").read_bytes():
            raise RuntimeError("Source changed during verification; retry from a stopped application")
        for name in ("instance.json", "uploads", "workspace.sqlite"):
            if (work / name).exists():
                (work / name).rename(dest / name)
        fingerprint = hashlib.sha256(json.dumps(original, sort_keys=True).encode()).hexdigest()
        (dest / "legacy-manifest.sha256").write_text(fingerprint + "\n")
        print(f"Verified identity and {len(attachments)} upload files; staged SQLite data: {dest}")


if __name__ == "__main__":
    main()
