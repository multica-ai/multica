"""Start the private deployment and hand its local owner's session to a browser."""

import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.request
import webbrowser


ROOT = Path(__file__).resolve().parents[1]
ENV = Path.home() / ".config/multica-personal/instance.env"
API = "http://127.0.0.1:38180"
WEB = "http://127.0.0.1:38130"


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


http = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


def request(path, *, data=None, token=None, key=None, origin=API):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    if key:
        headers["X-Personal-Key"] = key
    req = urllib.request.Request(origin + path, headers=headers,
                                 data=json.dumps(data).encode() if data is not None else None)
    with http.open(req, timeout=10) as response:
        return response.read()


def environment():
    ENV.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    if not ENV.exists():
        with ENV.open("x") as out:
            for name in ("POSTGRES_PASSWORD", "JWT_SECRET", "MULTICA_PERSONAL_KEY"):
                print(name + "=" + secrets.token_hex(32), file=out)
    return dict(line.split("=", 1) for line in ENV.read_text().splitlines())


def main(action):
    os.umask(0o077)
    env = environment()
    compose = ["docker", "compose", "-p", "multica-personal", "--env-file", str(ENV),
               "-f", str(ROOT / "docker-compose.personal.yml")]
    if action == "stop":
        subprocess.run(compose + ["stop"], check=True, env={**os.environ, **env})
        return
    if action == "start":
        subprocess.run(compose + ["up", "-d", "--build"], check=True, env={**os.environ, **env})
    for attempt in range(90 if action == "start" else 1):
        try:
            request("/health")
            request("/login", origin=WEB)
            break
        except (OSError, urllib.error.URLError):
            if action != "start" or attempt == 89:
                raise RuntimeError("本机服务尚未就绪，请运行 make personal")
            time.sleep(2)
    key = env["MULTICA_PERSONAL_KEY"]
    session = json.loads(request("/auth/personal/session", key=key, data={}))
    token = session["token"]
    spaces = json.loads(request("/api/workspaces", token=token))
    workspace = spaces[0] if spaces else json.loads(request(
        "/api/workspaces", data={"name": "Personal", "slug": "personal-board"}, token=token, key=key))
    request("/api/me/onboarding/complete", token=token,
            data={"completion_path": "skip_existing", "workspace_id": workspace["id"]})
    if not webbrowser.open(WEB + "/login#" + session["ticket"]):
        raise RuntimeError("未能打开默认浏览器，请在桌面会话运行 make personal-open")
    print("本机工作区：" + WEB)


if __name__ == "__main__":
    main(sys.argv[1])
