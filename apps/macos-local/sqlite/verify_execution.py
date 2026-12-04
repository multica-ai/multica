"""Run the packaged daemon against a fixture-only Codex executable, never a user CLI."""
import json
from pathlib import Path
import selectors
import subprocess
import sys
import tempfile
import time
import urllib.request
from fixture_ports import fixture_port


FAKE = """#!/bin/sh
case "$1" in --version|-V) echo 'codex-cli 0.120.0'; exit 0;; esac
case " $* " in *" app-server "*) ;; *) exit 0;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\\([0-9]*\\).*/\\1/p')
  case "$line" in
  *'"method":"initialize"'*) result='{"userAgent":"codex-local-fixture"}';;
  *'"method":"thread/start"'*|*'"method":"thread/resume"'*) result='{"thread":{"id":"fixture-thread"}}';;
  *'"method":"turn/start"'*)
    printf '{"id":%s,"result":{"turn":{"id":"fixture-turn"}}}\\n' "$id"
    printf '%s\\n' '{"method":"turn/started","params":{"threadId":"fixture-thread","turn":{"id":"fixture-turn"}}}' \
      '{"method":"item/completed","params":{"threadId":"fixture-thread","turnId":"fixture-turn","item":{"type":"agentMessage","id":"fixture-message","phase":"final_answer","text":"fixture-execution-confirmed"}}}' \
      '{"method":"turn/completed","params":{"threadId":"fixture-thread","turn":{"id":"fixture-turn","status":"completed"}}}'
    continue;;
  *) result='{}';;
  esac
  [ -z "$id" ] || printf '{"id":%s,"result":%s}\\n' "$id" "$result"
done
"""


def main():
    r = Path(sys.argv[1]).resolve(strict=True) / "Contents/Resources"
    cache = Path(__file__).resolve().parents[3] / ".multica/native-cache"
    data = Path(tempfile.mkdtemp(prefix="fake-agent-", dir=cache))
    port = fixture_port()
    api = "http://127.0.0.1:" + str(port+1)
    proc = subprocess.Popen([r/"node", r/"runtime.mjs", data, str(port), "feat_multica_native_verify"],
                            stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                            env={"HOME": str(data), "TMPDIR": str(data), "SHELL": "/usr/bin/false", "PATH": "/usr/bin:/bin"})
    try:
        with selectors.DefaultSelector() as s:
            s.register(proc.stdout, selectors.EVENT_READ)
            assert s.select(timeout=60) and b"/login#" in proc.stdout.readline()
        fake = data / ".local/bin/codex"
        fake.write_text(FAKE)
        fake.chmod(0o700)
        headers = {"Content-Type": "application/json", "X-Personal-Key": json.loads((data / "instance.json").read_text())[2]}
        def call(route, body=None):
            req = urllib.request.Request(api+route, data=None if body is None else json.dumps(body).encode(), headers=headers)
            with urllib.request.urlopen(req, timeout=15) as response:
                return json.load(response)
        session = call("/auth/personal/session", {})
        del headers["X-Personal-Key"]
        headers["Authorization"] = "Bearer " + session["token"]
        ws = call("/api/workspaces")[0]["id"]
        headers["X-Workspace-ID"] = ws
        for _ in range(60):
            runtimes = [rt for rt in call("/api/runtimes") if rt["provider"] == "codex" and rt["status"] == "online"]
            if runtimes:
                break
            time.sleep(0.5)
        assert runtimes, "packaged daemon did not register the fixture runtime"
        agent = call("/api/agents", {"name":"Offline fixture","runtime_id":runtimes[0]["id"],"visibility":"private"})
        issue = call("/api/issues", {"title":"Offline fixture execution","status":"todo","assignee_id":agent["id"],"assignee_type":"agent"})
        for _ in range(90):
            tasks = call("/api/issues/"+issue["id"]+"/task-runs")
            if "fixture-execution-confirmed" in json.dumps(tasks) and '"completed"' in json.dumps(tasks):
                break
            time.sleep(1)
        else:
            raise AssertionError("packaged task did not return the fixture result")
        chat = call("/api/chat/sessions", {"agent_id":agent["id"], "title":"Fixture chat"})
        messages = "/api/chat/sessions/"+chat["id"]+"/messages"
        call(messages, {"content":"Return the fixture output"})
        for _ in range(60):
            if any(row.get("role") == "assistant" and "fixture-execution-confirmed" in row.get("content","") for row in call(messages)):
                print("PASS: packaged daemon and fixture CLI completed an issue and wrote its direct chat reply")
                return
            time.sleep(1)
        raise AssertionError("no durable assistant reply")
    finally:
        proc.stdin.close()
        proc.wait(timeout=30)
        print("Execution fixture:",data)


if __name__ == "__main__":
    main()
