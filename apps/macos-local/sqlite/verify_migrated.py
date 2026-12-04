"""Read a migrated data copy through the packaged API, twice, without starting real agents."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import selectors
import sqlite3
import subprocess
import tempfile
import urllib.parse
import urllib.request
from fixture_ports import fixture_port


def verify(app, staged):
    r = app / "Contents/Resources"
    with tempfile.TemporaryDirectory(prefix="migration-check-", dir=staged.parent) as tmp:
        data = Path(tmp) / "data"
        subprocess.run(["/bin/cp", "-cR", staged, data], check=True)
        port = fixture_port()
        origin = "http://127.0.0.1:" + str(port)
        backend = "http://127.0.0.1:" + str(port + 1)
        key = json.loads((data / "instance.json").read_text())[2]
        with sqlite3.connect((data / "workspace.sqlite").as_uri() + "?immutable=1", uri=True) as c:
            issues = c.execute("SELECT workspace_id,id,title FROM issue").fetchall()
            uploads = c.execute("SELECT workspace_id,id,url FROM attachment").fetchall()
        for iteration in range(2):
            proc = subprocess.Popen([r / "node", r / "runtime.mjs", data, str(port), "feat_multica_native_verify"],
                                    env={"HOME": tmp, "PATH": "/usr/bin:/bin", "TMPDIR": tmp, "SHELL": "/usr/bin/false"},
                                    stdin=subprocess.PIPE, stdout=subprocess.PIPE)
            try:
                with selectors.DefaultSelector() as selector:
                    selector.register(proc.stdout, selectors.EVENT_READ)
                    if not selector.select(timeout=70) or not proc.stdout.readline().decode().startswith(origin + "/login#"):
                        raise RuntimeError("Packaged runtime did not open the migrated workspace")
                def fetch(route, workspace=None, method=None, body=None, headers=None, binary=False):
                    h = dict(headers or {})
                    if workspace:
                        h.update({"Authorization": "Bearer " + token, "X-Workspace-ID": workspace})
                    if body is not None:
                        h["Content-Type"] = "application/json"
                    req = urllib.request.Request(backend + route, headers=h, method=method,
                                                 data=json.dumps(body).encode() if body is not None else None)
                    with urllib.request.urlopen(req, timeout=30) as res:
                        return res.read() if binary else json.load(res)
                token = fetch("/auth/personal/session", method="POST", body={}, headers={"X-Personal-Key": key})["token"]
                for ws in {row[0] for row in issues}:
                    for suffix in ("", "/snoozed", "/unread-summary", "/archived/page"):
                        fetch("/api/inbox"+suffix,ws)
                    cursor=fetch("/api/search-index/manifest",ws)["cursor"]
                    fetch("/api/search-index/snapshot?limit=10",ws)
                    fetch("/api/search-index/changes",ws,body={"cursor":cursor,"limit":10})
                for ws, issue, title in issues:
                    if fetch("/api/issues/" + issue, ws)["title"] != title:
                        raise AssertionError("Issue identity or content differs")
                for ws, attachment, url in uploads:
                    relative = urllib.parse.unquote(urllib.parse.urlparse(url).path)
                    if not relative.startswith("/uploads/"):
                        raise ValueError("Non-local attachment in standalone database")
                    expected = (data / relative[1:]).resolve()
                    if data.resolve() not in expected.parents:
                        raise ValueError("Outside upload directory")
                    raw = fetch("/api/attachments/" + attachment + "/download", ws, binary=True)
                    if hashlib.sha256(raw).digest() != hashlib.sha256(expected.read_bytes()).digest():
                        raise AssertionError("Attachment download differs")
                print(f"Pass {iteration+1}: {len(issues)} migrated issues, {len(uploads)} exact binary downloads", flush=True)
            finally:
                proc.stdin.close()
                proc.wait(timeout=30)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("app", type=Path)
    parser.add_argument("staged", type=Path)
    args = parser.parse_args()
    verify(args.app.resolve(strict=True), args.staged.resolve(strict=True))
