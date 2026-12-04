"""Rehearse old -> new -> old using only a new synthetic native workspace."""
from contextlib import contextmanager
import http.server
import json
import os
from pathlib import Path
import plistlib
import selectors
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "sqlite"))
from fixture_ports import fixture_port

PIN = "custom-fixture/fixture-model"
OLD_REPLY = "OLD_FIXTURE_REPLY"
NEW_REPLY = "QWEN_UPGRADE_FIXTURE_REPLY"
KEY = "synthetic-upstream-key"


class Stub(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if (self.path != "/v1/messages" or body.get("model") != "fixture-model"
                or not body.get("stream")
                or (self.headers.get("Authorization") != f"Bearer {KEY}" and self.headers.get("x-api-key") != KEY)):
            self.send_error(400)
            return
        self.server.calls += 1
        prompt = json.dumps(body["messages"])
        for marker, required in self.server.expected:
            if marker in prompt:
                if not all(text in prompt for text in required):
                    self.send_error(400)
                    return
                reply = marker
                break
        else:
            self.send_error(400)
            return
        usage = {"input_tokens": 1, "output_tokens": 1}
        messages = [
            {"type": "message_start", "message": {"id": "msg_fixture", "type": "message", "role": "assistant",
             "content": [], "model": "fixture-model", "usage": usage, "stop_reason": None, "stop_sequence": None}},
            {"type": "content_block_start", "index": 0, "content_block": {"type": "text", "text": ""}},
            {"type": "content_block_delta", "index": 0, "delta": {"type": "text_delta", "text": reply}},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": "end_turn", "stop_sequence": None}, "usage": usage},
            {"type": "message_stop"},
        ]
        payload = "".join("event: " + event["type"] + "\ndata: " + json.dumps(event) + "\n\n" for event in messages).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


def fixture_bundle(candidate, root, endpoint):
    clone = root / "Multica Local.app"
    subprocess.run(["/bin/cp", "-cR", candidate, clone], check=True)
    pin = clone / "Contents/Resources/qwen-relay-pin.json"
    pin.write_text(json.dumps({"selection": PIN, "endpoint": endpoint + "/v1/messages"}))
    subprocess.run(["codesign", "--force", "-s", "-", clone], check=True, capture_output=True)
    subprocess.run(["codesign", "--verify", "--strict", clone], check=True)
    return clone


def eventually(fn, seconds=24):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        result = fn()
        if result:
            return result
        time.sleep(0.4)
    raise AssertionError("timed out waiting for fixture service")


@contextmanager
def serve(bundle, *, data, port, home, mode, certificate):
    resources = bundle / "Contents/Resources"
    endpoint = f"http://127.0.0.1:{port+1}"
    env = {"HOME": str(home), "PATH": "/usr/bin:/bin", "SHELL": "/bin/sh", "TMPDIR": str(home)}
    if certificate:
        env["NODE_EXTRA_CA_CERTS"] = str(certificate)
    with (home / "launcher.stderr").open("ab") as errlog, subprocess.Popen(
        [resources / "node", resources / "runtime.mjs", data, str(port), mode],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errlog, env=env,
    ) as proc:
        try:
            with selectors.DefaultSelector() as selector:
                selector.register(proc.stdout, selectors.EVENT_READ)
                assert selector.select(timeout=60) and b"/login#" in proc.stdout.readline(), "no bundled login ticket"
            local_key = json.loads((data / "instance.json").read_text())[2]
            headers = {"X-Personal-Key": local_key, "Content-Type": "application/json"}

            def call(route, payload=None):
                req = urllib.request.Request(endpoint + route, headers=headers,
                                             data=None if payload is None else json.dumps(payload).encode())
                with urllib.request.urlopen(req, timeout=8) as response:
                    return json.load(response)

            session = call("/auth/personal/session", {})
            del headers["X-Personal-Key"]
            headers["Authorization"] = "Bearer " + session["token"]
            ws = call("/api/workspaces")[0]["id"]
            headers["X-Workspace-ID"] = ws
            runtime = eventually(lambda: next((rt for rt in call("/api/runtimes")
                                               if rt["provider"] == "qwen" and rt["status"] == "online"), None))
            yield call, ws, runtime["id"]
        finally:
            proc.stdin.close()
            proc.wait(timeout=30)


def wait_for_reply(call, route, marker):
    return eventually(lambda: next((message for message in call(route)
                                    if message["role"] == "assistant" and marker in message.get("content", "")), None))


def exercise_issues(call, agent, folder, expect=lambda *_: None):
    folder.mkdir()
    marker = "ASSIGN_" + uuid.uuid4().hex[:10]
    reply = "MENTION_" + uuid.uuid4().hex[:10]
    project = call("/api/projects", {"title": "Isolated Qwen project", "description": "Synthetic project context"})
    call(f"/api/projects/{project['id']}/resources", {
        "resource_type": "local_directory",
        "resource_ref": {"local_path": str(folder), "daemon_id": "mac-native-local", "execution_mode": "in_place"},
    })
    title = "Isolated Qwen assignment"
    description = f"On direct assignment, return exactly {marker}. If there is a triggering comment, answer it instead."
    expect(marker, [title, "Synthetic project context"])
    issue = call("/api/issues", {"title": title, "description": description, "status": "todo",
                                "project_id": project["id"], "assignee_id": agent["id"], "assignee_type": "agent"})
    comments = f"/api/issues/{issue['id']}/comments"
    runs = f"/api/issues/{issue['id']}/task-runs"

    def check_run(marker):
        def completed_run():
            rows = call(runs)
            return next((row for row in rows if row["status"] == "completed" and
                         marker in json.dumps(row.get("result", ""))), None)
        row = eventually(completed_run)
        assert row["started_at"] and row["agent_id"] == agent["id"], row
        assert row["work_dir"] and not Path(row["work_dir"]).is_relative_to(folder), row
        return row

    def written_reply(marker, parent):
        return eventually(lambda: next((entry for entry in call(comments)
                                        if entry.get("author_id") == agent["id"] and entry.get("parent_id") == parent
                                        and marker in entry.get("content", "")), None))

    assigned = check_run(marker)
    written_reply(marker, None)
    expect(reply, [title, marker, "Synthetic project context"])
    trigger = call(comments, {"content": f"[@Qwen](mention://agent/{agent['id']}) "
                                        f"For this comment, ignore the assignment token and return exactly {reply}."})
    mentioned = check_run(reply)
    written_reply(reply, trigger["id"])
    assert assigned["id"] != mentioned["id"] and assigned["work_dir"] != mentioned["work_dir"]
    assert not list(folder.iterdir()), "the bound project directory was modified"
    print(f"Qwen Issue assignment: started and wrote {marker} to {issue['identifier']}; "
          f"mention: started and wrote {reply} under its trigger; distinct run dirs, project unchanged.", flush=True)


def main(old, candidate, qwen):
    identities = []
    for bundle in (old, candidate):
        with (bundle / "Contents/Info.plist").open("rb") as file:
            info = plistlib.load(file)
        identities.append((info["CFBundleName"], info["CFBundleIdentifier"]))
    assert identities == [("Multica Local", "local.multica.personal.mac")] * 2
    with tempfile.TemporaryDirectory(prefix="multica-qwen-upgrade-") as temp, \
            http.server.ThreadingHTTPServer(("127.0.0.1", 0), Stub) as upstream:
        root = Path(temp).resolve()
        data = root / "data"
        home = root / "home"
        cli = home / ".local/bin/qwen"
        cli.parent.mkdir(parents=True)
        cli.write_text(f"""#!/bin/sh
case "$1" in
  --version|-V) echo '1.0.0-preview.2'; exit ;;
esac
/bin/cat >/dev/null
echo '{{"type":"system","subtype":"init","session_id":"fixture-old-provider-session"}}'
echo '{json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": OLD_REPLY}]}})}'
echo '{json.dumps({"type": "result", "subtype": "success", "result": OLD_REPLY})}'
""")
        cli.chmod(0o700)
        cert, key = root / "cert.pem", root / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-subj", "/CN=127.0.0.1",
                        "-addext", "subjectAltName=IP:127.0.0.1", "-days", "1", "-out", cert, "-keyout", key],
                       check=True, capture_output=True)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(cert, key)
        upstream.socket = tls.wrap_socket(upstream.socket, server_side=True)
        upstream.calls = 0
        upstream.expected = [(NEW_REPLY, [])]
        threading.Thread(target=upstream.serve_forever, daemon=True).start()
        endpoint = f"https://127.0.0.1:{upstream.server_port}"
        model_config = home / ".qwen/settings.json"
        model_config.parent.mkdir()
        model_config.write_text(json.dumps({"providers": {"custom-fixture": {
            "protocol": "anthropic", "baseUrl": endpoint, "apiKey": KEY, "models": [{"model": "fixture-model"}],
        }}}))
        new = fixture_bundle(candidate, root, endpoint)
        fixed = {"data": data, "home": home, "port": fixture_port(), "certificate": cert}
        try:
            with serve(old, mode="multica_local", **fixed) as (call, ws, runtime):
                agent = call("/api/agents", {"name": "Existing Qwen", "runtime_id": runtime, "visibility": "private", "model": PIN})
                chat = call("/api/chat/sessions", {"agent_id": agent["id"], "title": "Existing Qwen Chat"})
                route = f"/api/chat/sessions/{chat['id']}/messages"
                call(route, {"content": "Old fixture prompt"})
                first = wait_for_reply(call, route, OLD_REPLY)
                print("Old build created the agent and Chat and persisted the fixture reply.", flush=True)
            cli.unlink()
            cli.symlink_to(qwen)
            with serve(new, mode="multica_local_qwen_upgrade", **fixed) as (call, new_ws, new_runtime):
                assert (new_ws, new_runtime) == (ws, runtime)
                same_agent = call(f"/api/agents/{agent['id']}")
                assert same_agent["id"] == agent["id"] and same_agent["runtime_id"] == runtime
                assert call(route)[-1]["id"] == first["id"]
                call(route, {"content": f"Return exactly {NEW_REPLY}."})
                second = wait_for_reply(call, route, NEW_REPLY)
                upstream.expected.clear()
                exercise_issues(call, same_agent, root / "project",
                                lambda marker, required: upstream.expected.insert(0, (marker, required)))
                assert upstream.calls == 3
                print(f"Candidate preserved workspace/runtime/agent/Chat IDs and got real Qwen CLI reply: {NEW_REPLY}", flush=True)
            with serve(old, mode="multica_local", **fixed) as (call, rollback_ws, rollback_runtime):
                assert (rollback_ws, rollback_runtime) == (ws, runtime)
                assert call(f"/api/agents/{agent['id']}")["id"] == agent["id"]
                messages = {entry["id"]: entry.get("content", "") for entry in call(route)}
                assert OLD_REPLY in messages[first["id"]] and NEW_REPLY in messages[second["id"]]
                print("Old build read both assistant replies from the same data after rollback.", flush=True)
        except Exception:
            for log in (home / "launcher.stderr", home / ".multica/profiles/mac-native-local/daemon.log"):
                if log.is_file():
                    print("\n".join(log.read_text(errors="replace").splitlines()[-32:]), file=sys.stderr)
            raise
        finally:
            upstream.shutdown()


def live(candidate, qwen):
    pin = json.loads((candidate / "Contents/Resources/qwen-relay-pin.json").read_text())["selection"]
    with tempfile.TemporaryDirectory(prefix="multica-qwen-live-") as temp:
        root = Path(temp).resolve()
        home = root / "home"
        cli = home / ".local/bin/qwen"
        cli.parent.mkdir(parents=True)
        cli.symlink_to(qwen)
        settings = home / ".qwen/settings.json"
        settings.parent.mkdir()
        settings.symlink_to(Path.home() / ".qwen/settings.json")
        with serve(candidate, mode="multica_local_qwen_upgrade", data=root / "data",
                   home=home, port=fixture_port(), certificate=None) as (call, _, runtime):
            agent = call("/api/agents", {"name": "Existing Qwen for synthetic Issue tests", "runtime_id": runtime,
                                         "visibility": "private", "model": pin})
            chat = call("/api/chat/sessions", {"agent_id": agent["id"], "title": "Qwen Chat regression"})
            route = f"/api/chat/sessions/{chat['id']}/messages"
            call(route, {"content": f"Return exactly {NEW_REPLY}, with no other text."})
            wait_for_reply(call, route, NEW_REPLY)
            print(f"Qwen standalone Chat: {NEW_REPLY}; model {pin}", flush=True)
            exercise_issues(call, call(f"/api/agents/{agent['id']}"), root / "project")


if __name__ == "__main__":
    if os.environ.get("MULTICA_RUN_REAL_AGENT_SMOKE") != "1":
        sys.exit("Set MULTICA_RUN_REAL_AGENT_SMOKE=1 to authorize the fixture-only local Qwen CLI.")
    if sys.argv[1] == "--live":
        live(*(Path(arg).resolve(strict=True) for arg in sys.argv[2:]))
    else:
        main(*(Path(arg).resolve(strict=True) for arg in sys.argv[1:]))
