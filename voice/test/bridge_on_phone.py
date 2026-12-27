#!/usr/bin/env python3
"""CallBridge on a real phone, without a call: `bridge_on_phone.py [--dex FILE] [SERIAL]`. It runs a second bridge under
its own socket name, beside the one that serves calls. Not part of `make check`, since it needs the phone.

A client that comes and goes on the control socket must not take the events away from the line, and a listener that is
gone while the state it last heard is wrong (`forget`, for test bridges only) must be found and registered again."""
import argparse, json, os, socket, subprocess, time

HERE = os.path.dirname(os.path.abspath(__file__))
NAME, PORT = "delta-call-test", 18897
REMOTE = f"/data/local/tmp/{NAME}.dex"

ap = argparse.ArgumentParser()
ap.add_argument("serial", nargs="?", default=os.environ.get("ANDROID_SERIAL"))
ap.add_argument("--dex", default=os.path.join(HERE, "..", "device", "callbridge.dex"))
args = ap.parse_args()
adb = ["adb"] + (["-s", args.serial] if args.serial else [])


class Line:
    def __init__(self):
        self.s = socket.create_connection(("127.0.0.1", PORT))
        self.f = self.s.makefile("r")

    def send(self, cmd):
        self.s.sendall((json.dumps({"cmd": cmd}) + "\n").encode())

    def until(self, what, true, s=3):
        end = time.time() + s
        while (left := end - time.time()) > 0:
            self.s.settimeout(left)
            try:
                e = json.loads(self.f.readline())
            except TimeoutError:
                break
            if true(e):
                print("ok  ", what, json.dumps(e), flush=True)
                return e
        raise SystemExit(f"FAIL {what}: nothing in {s} s")


subprocess.run([*adb, "push", args.dex, REMOTE], check=True, stdout=subprocess.DEVNULL)
bridge = subprocess.Popen([*adb, "shell", f"CLASSPATH={REMOTE} app_process / CallBridge {NAME} 2>&1"], stdout=subprocess.PIPE, text=True)
try:
    while "ready" not in (line := bridge.stdout.readline()):
        assert line, "the bridge did not start"
    subprocess.run([*adb, "forward", f"tcp:{PORT}", f"localabstract:{NAME}"], check=True, stdout=subprocess.DEVNULL)
    line = Line()
    line.send("ping")
    line.until("the line gets an answer", lambda e: e["event"] == "pong" and e["listening"])
    for sent in (b"", b"GET / HTTP/1.1\r\n\r\n"):
        with socket.create_connection(("127.0.0.1", PORT)) as stray:
            stray.sendall(sent)
            time.sleep(.3)
        time.sleep(.3)
        line.send("state")
        line.until(f"and after a stray client that sent {sent[:5]!r}", lambda e: e["event"] == "ok")
    other = Line()
    other.send("ping")
    other.until("a second client with commands is answered", lambda e: e["event"] == "pong")
    other.s.shutdown(socket.SHUT_RDWR)
    time.sleep(.3)
    line.send("ping")
    line.until("and the line's next ping brings its events back", lambda e: e["event"] == "pong")
    line.send("forget")
    line.until("the listener is gone, the last state heard is wrong", lambda e: e["event"] == "state" and e["call"] == "offhook")
    line.until("the bridge listens again and hears the real state", lambda e: e["event"] == "state" and e["call"] == "idle", 8)
    time.sleep(1.5)
    line.send("ping")
    line.until("and says so", lambda e: e["event"] == "pong" and e["listening"] and e["call"] == "idle")
finally:
    subprocess.run([*adb, "forward", "--remove", f"tcp:{PORT}"], stderr=subprocess.DEVNULL)
    subprocess.run([*adb, "shell", f"pkill -f '[C]allBridge {NAME}'; rm -f {REMOTE}"])
    print("bridge:", bridge.stdout.read().strip().replace("\n", "\nbridge: "))
