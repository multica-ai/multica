"""Exercise the SQLite backend through HTTP using an isolated local instance."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import secrets
import socket
import sqlite3
import subprocess
import tempfile
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--api", type=Path, required=True)
    args = parser.parse_args()
    cache = Path(__file__).resolve().parents[3] / ".multica/native-cache"
    fixture = Path(tempfile.mkdtemp(prefix="sqlite-smoke-", dir=cache))
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    origin = "http://127.0.0.1:" + str(port)
    key = secrets.token_hex(32)
    env = {
        "PATH": "/usr/bin:/bin",
        "HOME": str(fixture),
        "TMPDIR": os.environ.get("TMPDIR", "/tmp"),
        "LANG": "C",
        "PORT": str(port),
        "APP_ENV": "production",
        "MULTICA_NATIVE_LOCAL": "1",
        "MULTICA_PERSONAL": "1",
        "MULTICA_PERSONAL_KEY": key,
        "JWT_SECRET": secrets.token_hex(32),
        "DATABASE_URL": (fixture / "workspace.sqlite").as_uri().replace("file:", "sqlite:"),
        "MULTICA_APP_URL": origin,
        "FRONTEND_ORIGIN": origin,
        "REMOTE_API_URL": origin,
        "ALLOW_SIGNUP": "false",
        "ALLOWED_EMAILS": "owner@personal.invalid",
        "ACCESS_ALLOWED_EMAILS": "owner@personal.invalid",
        "ANALYTICS_DISABLED": "true",
        "DO_NOT_TRACK": "1",
        "LOCAL_UPLOAD_DIR": str(fixture / "uploads"),
    }
    headers = {"X-Personal-Key": key}
    process = None
    log = (fixture / "api.log").open("ab")

    def request(route, body=None, method=None, content_type="application/json", extra_headers=None):
        data = json.dumps(body).encode() if body is not None and not isinstance(body, bytes) else body
        request_headers = dict(headers)
        request_headers.update(extra_headers or {})
        if data is not None:
            request_headers["Content-Type"] = content_type
        req = urllib.request.Request(origin + route, data=data, headers=request_headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=25) as response:
                content = response.read()
                if "application/json" in response.headers.get("Content-Type", ""):
                    return json.loads(content)
                return content
        except urllib.error.HTTPError as error:
            raise AssertionError(f"{req.get_method()} {route}: {error.code}: {error.read().decode()}") from error

    def start():
        nonlocal process
        process = subprocess.Popen([str(args.api.resolve())], env=env, stdout=log, stderr=log)
        for _ in range(100):
            if process.poll() is not None:
                raise AssertionError(f"backend exited: {process.returncode}")
            try:
                with urllib.request.urlopen(origin + "/health", timeout=1):
                    return
            except (OSError, urllib.error.URLError):
                time.sleep(0.15)
        raise AssertionError("backend did not become ready")

    def stop():
        nonlocal process
        if process is None:
            return
        process.terminate()
        try:
            process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
        process = None

    try:
        start()
        session = request("/auth/personal/session", {})
        headers.clear()
        headers["Authorization"] = "Bearer " + session["token"]
        workspaces = request("/api/workspaces")
        if not workspaces:
            headers["X-Personal-Key"] = key
            request("/api/workspaces", {"name": "SQLite validation", "slug": "sqlite-validation", "issue_prefix": "SQL"})
            del headers["X-Personal-Key"]
            workspaces = request("/api/workspaces")
        assert len(workspaces) == 1, workspaces
        headers["X-Workspace-ID"] = workspaces[0]["id"]
        title = "SQLite \u4e2d\u6587 persistence 'quoted'"
        issue = request("/api/issues", {"title": title, "status": "todo", "allow_duplicate": True})
        issue_id = issue["id"]
        comment = request("/api/issues/" + issue_id + "/comments", {"content": "SQLite comment \u4e2d\u6587"})
        assert comment["created_at"] == comment["updated_at"], comment
        edited = request("/api/comments/" + comment["id"], {
            "content": "SQLite comment edited \u4e2d\u6587", "expected_revision": comment["revision"],
        }, method="PUT")
        assert edited["content"] == "SQLite comment edited \u4e2d\u6587", edited
        credential = request("/api/workspaces/" + workspaces[0]["id"] + "/native-daemon", {},
                             extra_headers={"X-Personal-Key": key})
        registered = request("/api/daemon/register", {
            "workspace_id": workspaces[0]["id"], "daemon_id": "mac-native-local",
            "device_name": "SQLite isolated fixture", "cli_version": "0.0.0",
            "runtimes": [{"name": "SQLite fake codex", "type": "codex",
                          "runtime_mode": "local", "version": "0.0.0", "status": "online"}],
        }, extra_headers={"Authorization": "Bearer " + credential["token"]})
        assert len(registered["runtimes"]) == 1, registered
        runtime_id = registered["runtimes"][0]["id"]
        agent = request("/api/agents", {
            "name": "SQLite synthetic agent", "runtime_id": runtime_id,
            "visibility": "private", "max_concurrent_tasks": 1,
        })
        assert agent["runtime_id"] == runtime_id, agent
        second = request("/api/agents", {"name": "SQLite handoff recipient", "runtime_id": runtime_id,
                                         "visibility": "private", "max_concurrent_tasks": 1})
        daemon = {"Authorization": "Bearer " + credential["token"]}
        claim_route = "/api/daemon/runtimes/" + runtime_id + "/tasks/claim"
        assigned = request("/api/issues", {"title": "Native dispatch", "status": "todo",
                                           "assignee_type": "agent", "assignee_id": agent["id"]})
        with ThreadPoolExecutor(max_workers=2) as workers:
            claims = list(workers.map(lambda _: request(claim_route, {}, extra_headers=daemon)["task"], range(2)))
        tasks = [t for t in claims if t]
        assert len(tasks) == 1 and tasks[0]["agent_id"] == agent["id"], "expected one claim by assigned agent"
        task = tasks[0]
        def action(task, name, body):
            return request("/api/daemon/tasks/" + task["id"] + "/" + name, body, extra_headers=daemon)
        action(task, "start", {"runtime_id": runtime_id, "dispatched_at": task["dispatched_at"]})
        request("/api/issues/" + assigned["id"], {"assignee_type": "agent", "assignee_id": second["id"]},
                method="PUT", extra_headers={"Authorization": "Bearer " + task["auth_token"]})
        action(task, "complete", {"output": "Handed off"})
        handoff = request(claim_route, {}, extra_headers=daemon)["task"]
        assert handoff and handoff["agent_id"] == second["id"], "handoff did not enqueue the second agent"
        action(handoff, "start", {"runtime_id": runtime_id, "dispatched_at": handoff["dispatched_at"]})
        action(handoff, "complete", {"output": "Finished handoff"})
        query = {"scope": {"kind": "workspace"}, "sort": {"field": "title", "direction": "asc"}}
        groups = request("/api/issues/table/groups", {"query": query, "group": {"kind": "status"}})
        assert groups["total"] == 2
        rows = request("/api/issues/table/rows", {"query": query, "group": {"kind": "none"}})
        assert {v["issue"]["id"] for v in rows["rows"]} == {issue_id, assigned["id"]}
        facets = request("/api/issues/table/facets", {"query": query, "facets": [{"kind": "status"}, {"kind": "priority"}]})
        assert facets["total"] == 2 and len(facets["facets"]) == 2
        wakeup = request("/api/issues/" + issue_id + "/wakeups", {
            "agent_id": agent["id"], "kind": "event", "mode": "once",
            "event_types": ["comment.created"], "instruction": "Acknowledge this comment",
        })
        request("/api/issues/" + issue_id + "/comments", {"content": "Wake the test agent"})
        with sqlite3.connect((fixture / "workspace.sqlite").as_uri() + "?mode=ro", uri=True) as reader:
            assert reader.execute("SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=? AND event_type='comment.created'",
                                  (wakeup["id"],)).fetchone()[0] == 1
        boundary = "native-sqlite-" + secrets.token_hex(12)
        attachment_bytes = b"SQLite attachment\x00\xff\n"
        upload_body = (
            f"--{boundary}\r\nContent-Disposition: form-data; name=\"issue_id\"\r\n\r\n{issue_id}\r\n"
            f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"native.bin\"\r\n"
            "Content-Type: application/octet-stream\r\n\r\n"
        ).encode() + attachment_bytes + f"\r\n--{boundary}--\r\n".encode()
        attachment = request("/api/upload-file", upload_body, content_type="multipart/form-data; boundary=" + boundary)
        stop()
        start()
        assert request("/api/issues/" + issue_id)["title"] == title
        comments = request("/api/issues/" + issue_id + "/comments")
        assert "SQLite comment edited" in json.dumps(comments), comments
        assert request("/api/attachments/" + attachment["id"] + "/download") == attachment_bytes
        for _ in range(50):
            resumed = request(claim_route, {}, extra_headers=daemon)["task"]
            if resumed:
                with sqlite3.connect((fixture / "workspace.sqlite").as_uri() + "?mode=ro", uri=True) as reader:
                    ctx, = reader.execute("SELECT context FROM agent_task_queue WHERE id=?", (resumed["id"],)).fetchone()
                assert json.loads(ctx)["wakeup_id"] == wakeup["id"]
                action(resumed, "start", {"runtime_id": runtime_id, "dispatched_at": resumed["dispatched_at"]})
                action(resumed, "complete", {"output": "Acknowledged wakeup"})
                break
            time.sleep(2)
        else:
            raise AssertionError("scheduler did not dispatch the persisted event wakeup")
        print("PASS: SQLite lifecycle, concurrent claim, task start/complete, agent handoff, event wakeup receipt, binary attachment and restart")
        print("Fixture:", fixture)
    except Exception:
        log.flush()
        print("Fixture:", fixture)
        print((fixture / "api.log").read_text(errors="replace")[-16000:])
        raise
    finally:
        stop()
        log.close()


if __name__ == "__main__":
    main()
