"""Run simulator tests against an isolated, stateful HTTP fixture."""

import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import subprocess
import sys
import threading
import time
from datetime import datetime, timedelta, timezone
from urllib.parse import urlsplit, parse_qs


def ago(seconds):
    return (
        (datetime.now(timezone.utc) - timedelta(seconds=seconds))
        .isoformat()
        .replace("+00:00", "Z")
    )


user = dict(id="me", name="Alex", email="demo@example.com")
spaces = [
    dict(id="w", name="Studio", slug="studio"),
    dict(id="b", name="Atlas", slug="atlas"),
]
agents = [
    dict(
        id=key,
        name=name,
        avatar_url="emoji:" + icon,
        owner_id="me",
        permission_mode="private",
    )
    for key, name, icon in [("nova", "Nova", "🐳"), ("pico", "Pico", "🦊")]
]
squad = dict(id="team", name="Research", leader_id="nova")
titles = [
    "Weekly report schedule",
    "Group customer feedback",
    "Review new invitation copy",
    "Improve workspace switching",
    "Prepare the Friday demo",
    "Check sign-in on slow networks",
]
bodies = [
    "The snapshot is ready at 8:42. Can we send the report at 9 on Monday?",
    "I found 86 responses. Should we merge repeat requests?",
    "Could you review the opening paragraph?",
    "Keep the last workspace on small screens.",
    "The two-minute walkthrough is ready.",
    "The sign-in fix passed the offline test.",
]


def comment(i, text, author="me", **other):
    return dict(
        id=i,
        issue_id="i1",
        author_id=author,
        author_type="member" if author in ("me", "lin") else "agent",
        content=text,
        created_at=ago(1),
        **other,
    )


def run(i, agent="nova", status="running", age=135, **other):
    return dict(
        id=i,
        agent_id=agent,
        kind="comment",
        status=status,
        issue_id="i1",
        workspace_id="w",
        started_at=ago(age),
        created_at=ago(age + 5),
        trigger_summary="Review this week’s feedback",
        can_supplement=agent == "nova",
        supplement_capability="task-supplement-v1",
        **other,
    )


def reset():
    global notes, issues, runs, comments, requests, writes
    requests = {}
    writes = set()
    notes = [
        dict(
            id=str(i),
            issue_id=f"i{i}",
            workspace_id="w",
            title=t,
            type="mentioned",
            actor_type="agent",
            actor_id="nova" if i % 2 else "pico",
            created_at=ago(120 + i * 550),
            body=bodies[i],
            read=i > 2,
            details={"comment_id": f"c{i}"},
        )
        for i, t in enumerate(titles)
    ]
    issues = [
        dict(
            id=f"i{i}",
            title=t,
            identifier=f"MUL-{248 + i}",
            status="in_progress",
            assignee_type="agent",
            assignee_id="nova",
            workspace_id="w",
        )
        for i, t in enumerate(titles)
    ]
    issues[3].update(assignee_type="member", assignee_id="me")
    runs = [
        run("a"),
        run("b", "pico", age=87),
        run("old", status="failed", age=325, completed_at=ago(289)),
        run("locked", "pico", "failed", age=455, restricted=True),
        run("purged", "pico", "completed", age=500, transcript_purged_at=ago(1)),
    ]
    comments = {
        "i3": [
            dict(
                comment(f"long{n}", "Check the draft on small screens. " * 6, "lin"),
                issue_id="i3",
                created_at=ago(900 - n),
            )
            for n in range(12)
        ]
        + [
            dict(
                comment(
                    "result",
                    "The selection now survives a relaunch.",
                    "nova",
                    source_task_id="done",
                ),
                issue_id="i3",
            )
        ],
        "i0": [
            dict(
                comment(
                    "early",
                    "The team meets at 9:30 on Monday. Can we read the report before the meeting?",
                    "lin",
                ),
                created_at=ago(900),
                issue_id="i0",
            ),
            dict(
                comment("c0", bodies[0], "pico"),
                issue_id="i0",
                attachments=[
                    dict(id="photo", content_type="image/png", filename="Multica.png")
                ],
            ),
        ],
        "i1": [
            dict(
                comment(
                    "c1",
                    "Rank the top three issues by affected customers. Keep one quote per issue.",
                ),
                created_at=ago(200),
            ),
            dict(
                comment("c2", "Pico, please check the interview sample.", "lin"),
                created_at=ago(80),
            ),
        ],
    }


class Server(BaseHTTPRequestHandler):
    def respond(self, value, status=200, image=False):
        body = value if image else json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "image/png" if image else "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        parts = urlsplit(self.path)
        path, q = parts.path, parse_qs(parts.query)
        post = self.command == "POST"
        data = (
            json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))))
            if post
            else {}
        )
        send = self.respond
        if path == "/auth/send-code":
            return send({})
        if path == "/auth/verify-code":
            reset()
            return send(dict(token="fixture", user=user))
        if self.headers.get("Authorization") != "Bearer fixture":
            return send({}, 401)
        if path == "/api/me":
            return send(user)
        if path == "/api/auth/refresh":
            return send({"renewed": False})
        if path == "/api/workspaces":
            return send(spaces)
        ws = self.headers.get("X-Workspace-ID")
        if ws not in ("w", "b"):
            return send({}, 403)
        if path == f"/api/workspaces/{ws}/members":
            return send(
                [
                    dict(user, user_id="me", role="owner"),
                    dict(name="Lin", user_id="lin", id="other"),
                ]
            )
        if path == "/api/agents":
            return send(agents)
        if path == "/api/squads":
            return send([squad])
        if path == "/api/inbox":
            return send(
                [n for n in notes if n["issue_id"] in {i["id"] for i in issues}]
                if ws == "w"
                else []
            )
        if path == "/api/inbox/unread-count":
            return send(
                dict(count=sum(not n["read"] for n in notes) if ws == "w" else 0)
            )
        if path.endswith("/read"):
            notes[int(path.split("/")[-2])]["read"] = True
            return send({})
        if path == "/api/attachments/photo/download":
            time.sleep(0.35)
            return send(
                Path(
                    "Multica/Assets.xcassets/AppIcon.appiconset/icon.png"
                ).read_bytes(),
                image=True,
            )
        if path == "/api/agent-task-snapshot":
            return send(runs if ws == "w" else [])
        if path == "/api/issues":
            if post:
                row = dict(data, id="new", workspace_id=ws, identifier="MUL-255")
                issues.insert(0, row)
                return send(row, 201)
            rows = issues if "created_by_user_id" in q and ws == "w" else []
            if q.get("assignee_id") == ["me"]:
                rows = [i for i in issues if i.get("assignee_id") == "me"]
            return send(
                dict(
                    issues=rows,
                    created_by_user_id=q.get("created_by_user_id", [""])[0],
                    total=len(rows),
                )
            )
        if path.endswith("/messages"):
            task = path.split("/")[-2]
            if task in ("locked", "b"):
                return send({}, 404)
            return send(
                [
                    dict(
                        seq=n,
                        task_id=task,
                        type=kind,
                        content=text,
                        tool=text,
                        call_id=str(n // 2),
                    )
                    for n, (kind, text) in enumerate(
                        [
                            ("tool_use", "Read feedback"),
                            ("tool_result", ""),
                            ("tool_use", "Group similar reports"),
                            ("tool_result", ""),
                            (
                                "text",
                                "I found 86 reports. I’m checking for repeat submissions.",
                            ),
                            (
                                "text",
                                "I’ll keep one quote for each of the top three issues.",
                            ),
                            ("tool_use", "Verify affected customers"),
                        ]
                    )
                ]
            )
        if path.startswith("/api/tasks/") and path.endswith("/cancel"):
            task = path.split("/")[-2]
            if task == "denied":
                return send({}, 403)
            if task == "unstopped":
                # A gateway failure before the write reaches the API.
                if "stop-lost" in writes:
                    return send({}, 403)
                writes.add("stop-lost")
                return send({}, 503)
            if task in writes:
                return send({}, 409)
            writes.add(task)
            next(r for r in runs if r["id"] == task).update(
                status="cancelled", completed_at=ago(0)
            )
            return send({}, 503)
        row = next(
            (i for i in issues if path.startswith("/api/issues/" + i["id"])), None
        )
        if not row:
            return send({}, 404)
        issue = row["id"]
        if path.endswith("/" + issue):
            if issue == "i3" and "offline" not in writes:
                writes.add("offline")
                return send({}, 503)
            return send(row)
        if path.endswith("/task-runs"):
            if issue == "i4":
                return send(
                    [
                        dict(run("unstopped"), issue_id=issue),
                        dict(run("original", "pico", "failed"), issue_id=issue),
                        dict(run("sibling", "pico", "cancelled"), issue_id=issue),
                    ]
                )
            if issue == "i3":
                return send(
                    [
                        dict(
                            run("wait", "pico", "queued"),
                            issue_id=issue,
                            started_at=None,
                        ),
                        dict(
                            run("done", status="completed"),
                            issue_id=issue,
                            completed_at=ago(50),
                        ),
                    ]
                )
            if issue == "i2":
                if "direct" in writes:
                    return send(
                        [
                            dict(run("direct", age=2), issue_id=issue),
                            dict(run("denied", "pico"), issue_id=issue),
                        ]
                    )
                return send(
                    [
                        dict(run("source", status="failed"), issue_id=issue),
                        dict(run("denied", "pico"), issue_id=issue),
                    ]
                )
            return send(runs if issue == "i1" else [])
        if path.endswith("/rerun"):
            if issue == "i4":
                assert data["task_id"] == "original"
                if "rerun-lost" in writes:
                    return send({}, 403)
                writes.add("rerun-lost")
                return send({}, 503)
            if issue == "i2":
                assert data["task_id"] == "source" and "direct" not in writes
                writes.add("direct")
                return send(dict(run("direct", age=2), issue_id=issue), 202)
            if "again" in writes:
                return send({}, 409)
            writes.add("again")
            runs.insert(
                0, run("new", age=0, attribution=dict(rerun_of_task_id=data["task_id"]))
            )
            return send({}, 503)
        thread = comments.setdefault(issue, [])
        if path.endswith("/comments"):
            if not post:
                return send(thread)
            assert "steer" not in data and "steer_task_ids" not in data
            key = self.headers["Idempotency-Key"]
            assert key and key not in requests
            if "uncertain" in data["content"]:
                assert data.get("parent_id") == "c1"
                assert "[@Lin](mention://member/lin)" in data["content"]
            value = dict(
                comment(
                    "sent" + str(len(thread)),
                    data["content"],
                    parent_id=data.get("parent_id"),
                ),
                issue_id=issue,
            )
            thread.append(value)
            requests[key] = value
            if "uncertain" in data["content"]:
                next(c for c in thread if c["id"] == "c1")["deleted_at"] = ago(0)
                return send({}, 503)
            return send(value, 201)
        if path.endswith("/idempotent"):
            value = requests[self.headers["Idempotency-Key"]]
            assert q.get("parent_id", [None])[0] == value["parent_id"]
            return send(value)
        if path.endswith("/supplements"):
            key = data["client_request_id"]
            if key in requests:
                return send(requests[key])
            task = path.split("/")[-2]
            content = data["content"]
            if content == "lost":
                issues.remove(row)
                return send({}, 403)
            if content == "ended":
                next(r for r in runs if r["id"] == task).update(
                    status="completed", completed_at=ago(0)
                )
                return send({"code": "task_supplement_turn_ended"}, 409)
            status = "failed" if content == "timeout" else "delivered"
            value = comment(
                "extra" + str(len(thread)),
                content,
                supplements=[
                    dict(
                        task_id=task,
                        status=status,
                        failure_reason="timeout" if status == "failed" else None,
                    )
                ],
            )
            thread.append(value)
            requests[key] = value
            return send({}, 503) if "Merge" in content else send(value, 201)
        if path.endswith("/retry"):
            value = next(c for c in thread if c["id"] == path.split("/")[-2])
            value["supplements"][0].update(status="delivered", failure_reason=None)
            return send({"supplement_status": "delivered"})
        return send({}, 404)

    do_POST = do_GET


if __name__ == "__main__":
    reset()
    with ThreadingHTTPServer(("127.0.0.1", 0), Server) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        os.environ["TEST_RUNNER_MULTICA_FIXTURE_PORT"] = str(server.server_port)
        sys.exit(
            subprocess.call(
                [
                    "xcodebuild",
                    "-scheme",
                    "Multica",
                    "-parallel-testing-enabled",
                    "NO",
                    *sys.argv[1:],
                ]
            )
        )
