"""Drive the signed bundle in an isolated login-session fixture on macOS."""
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import time


def listening(port):
    with socket.socket() as sock:
        sock.settimeout(1)
        return sock.connect_ex(("127.0.0.1", port)) == 0


app = Path(sys.argv[1]).resolve(strict=True)
ports = range(39263, 39266)
assert not any(map(listening, ports)), "verification ports already occupied"
with tempfile.TemporaryDirectory(prefix="native-test-") as tmp:
    driver = Path(tmp) / "windows.dylib"
    subprocess.run(["xcrun", "clang", "-fobjc-arc", "-dynamiclib", "-framework",
                    "AppKit", "-framework", "WebKit", Path(__file__).with_suffix(".m"),
                    "-o", driver], check=True)
    log = Path(tmp) / "events"
    with log.open("w") as output:
        proc = subprocess.Popen([app / "Contents/MacOS/MulticaLocal", "--verify-local"],
                                env={**os.environ, "TMPDIR": tmp,
                                     "DYLD_INSERT_LIBRARIES": str(driver)}, stdout=output)
    try:
        reopened = False
        for _ in range(1200):
            events = log.read_text().splitlines()
            if not reopened and "closed" in events:
                assert proc.poll() is None and all(map(listening, ports))
                # Launch Services delivers the same reopen event as opening
                # the running app from the Dock. Address the test bundle only.
                subprocess.run(["open", "-a", app], check=True)
                reopened = True
            if proc.poll() is not None:
                break
            time.sleep(0.1)
        assert proc.poll() == 0, (proc.poll(), log.read_text())
        assert log.read_text().splitlines() == [
            "board-loaded", "minimized", "restored", "closed", "reopened", "quit-without-window",
        ], log.read_text()
        assert not any(map(listening, ports)), "service still listening after quit"
        print(log.read_text(), end="")
        print("exit 0; ports 39263-39265 released")
    finally:
        if proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=20)
