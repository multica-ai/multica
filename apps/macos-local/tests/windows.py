"""Drive the signed bundle in an isolated login-session fixture on macOS."""
import ctypes
import os
from pathlib import Path
import plistlib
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
registry = plistlib.loads(subprocess.check_output(["ioreg", "-a", "-n", "Root", "-d1"]))
root = registry[0] if isinstance(registry, list) else registry
if any(session.get("CGSSessionScreenIsLocked") and session.get("kCGSSessionOnConsoleKey")
       for session in root.get("IOConsoleUsers", [])):
    sys.exit("Window shortcut verification needs an unlocked macOS console session.")
ports = range(39263, 39265)
assert not any(map(listening, ports)), "verification ports already occupied"
with tempfile.TemporaryDirectory(prefix="native-test-") as tmp:
    driver = Path(tmp) / "windows.dylib"
    subprocess.run(["xcrun", "clang", "-fobjc-arc", "-dynamiclib", "-framework",
                    "AppKit", "-framework", "WebKit", "-framework", "CoreGraphics", Path(__file__).with_suffix(".m"),
                    "-o", driver], check=True)
    log = Path(tmp) / "events"
    visible_quit = "--quit-visible" in sys.argv[2:]
    on_screen = ctypes.CDLL(str(driver)).boardOnScreen
    on_screen.argtypes, on_screen.restype = [ctypes.c_int], ctypes.c_bool
    with log.open("w") as output:
        proc = subprocess.Popen([app / "Contents/MacOS/MulticaLocal", "--verify-local",
                                 *(["--verify-quit-visible"] if visible_quit else [])],
                                env={**os.environ, "TMPDIR": tmp,
                                     "DYLD_INSERT_LIBRARIES": str(driver)}, stdout=output)
    try:
        reopened = False
        hidden_at = None
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            events = log.read_text().splitlines()
            if visible_quit and any(e.startswith("quit-visible ") for e in events):
                if hidden_at is None and not on_screen(proc.pid):
                    hidden_at = time.clock_gettime(time.CLOCK_MONOTONIC)
            if not reopened and "closed" in events:
                assert proc.poll() is None and all(map(listening, ports))
                # Launch Services delivers the same reopen event as opening
                # the running app from the Dock. Address the test bundle only.
                subprocess.run(["open", "-a", app], check=True)
                reopened = True
            if proc.poll() is not None:
                break
            time.sleep(0.02 if visible_quit else 0.1)
        exited_at = time.clock_gettime(time.CLOCK_MONOTONIC)
        assert proc.poll() == 0, (proc.poll(), log.read_text())
        info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
        if visible_quit:
            assert len(events) == 2 and events[0] == "board-loaded" and events[1].startswith("quit-visible "), events
            sent_at = float(events[1].split()[1])
            assert hidden_at is not None
            print(f"window hidden: {hidden_at - sent_at:.3f}s; process exited: {exited_at - sent_at:.3f}s", flush=True)
            assert 0 <= hidden_at - sent_at < 0.5, "Quit left the board on screen"
            assert exited_at - sent_at < 3, "Idle quit waited for the service drain timeout"
        else:
            assert log.read_text().splitlines() == [
                "board-loaded", f"settings-version {info['CFBundleShortVersionString']} ({info['CFBundleVersion']}) SQLite",
                "minimized", "restored", "closed", "reopened", "quit-without-window",
            ], log.read_text()
        assert not any(map(listening, ports)), "service still listening after quit"
        print(log.read_text(), end="")
        print("exit 0; ports 39263-39264 released")
    finally:
        if proc.poll() is None:
            proc.terminate()
            proc.wait(timeout=20)
