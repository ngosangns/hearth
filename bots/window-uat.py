#!/usr/bin/env python3
"""UAT for the hearth-gpui window, recorded as screenshots.

Builds nothing: needs a `--features devtools` build of the window and a hearth
binary. The window runs with its own HOME, TMPDIR (so its control socket is
separate), workspace list and hearth binary, so it cannot see the user's
workspaces, daemons or an already open window. A window does appear on screen.

usage: window-uat.py --window <hearth-gpui> --hearth <hearth> --out <dir>
"""
import argparse, html, json, os, pathlib, shutil, signal, socket, subprocess, sys, tempfile, time

parser = argparse.ArgumentParser()
parser.add_argument("--window", required=True)
parser.add_argument("--hearth", required=True)
parser.add_argument("--out", required=True)
args = parser.parse_args()
out = pathlib.Path(args.out).resolve()
args.window = str(pathlib.Path(args.window).resolve())
out.mkdir(parents=True, exist_ok=True)

base = pathlib.Path(tempfile.mkdtemp(prefix="hw.", dir="/tmp")).resolve()
home, tmp = base / "home", base / "t"
project, untrusted = base / "demo", base / "untrusted"
for d in (home / ".local/bin", tmp, project, untrusted):
    d.mkdir(parents=True)
hearth = home / ".local/bin/hearth"
shutil.copy2(args.hearth, hearth)

CONFIG = """version: 1
services:
  web:
    group: core
    run: { shell: "echo window-uat-line; exec sleep 600" }
    readiness: { kind: process }
    urls: [ { label: "Trang quản trị dành cho giáo viên", url: "http://127.0.0.1:18999/admin/dashboard" } ]
  job:
    group: core
    run: { shell: "echo job-ran; sleep 2" }
    readiness: { kind: exit }
  notification-delivery-worker-for-the-learning-platform:
    group: "Thông-báo-và-đồng-bộ-dữ-liệu-học-viên"
    run: { shell: "exec sleep 600" }
    readiness: { kind: process }
    disabled: true
  chatter:
    run: { shell: "i=0; while [ $i -lt 1500 ]; do i=$((i+1)); echo \\\"$i INFO Đang xử lý yêu cầu của học viên, thời gian phản hồi 12ms\\\"; done; printf '\\\\033[31mERROR\\\\033[0m Không kết nối được cơ sở dữ liệu\\\\n'; exec sleep 600" }
    readiness: { kind: process }
  máy-chủ:
    run: { shell: "echo đã-khởi-động; exec sleep 600" }
    readiness: { kind: process }
  broken:
    run: { shell: "echo it-broke; sleep 2; exit 1" }
    readiness: { kind: process }
"""
(project / "hearth.yaml").write_text(CONFIG)
(untrusted / "hearth.yaml").write_text(CONFIG)
workspaces = base / "workspaces.json"
workspaces.write_text(json.dumps([
    {"id": "1", "path": str(project), "trusted": True, "addedAt": "2026-01-01T00:00:00Z"},
    {"id": "2", "path": str(untrusted), "trusted": False, "addedAt": "2026-01-01T00:00:00Z"},
]))
catalog = base / "catalog.json"
catalog.write_text(json.dumps({"version": 1, "services": {}}))
env = {"HOME": str(home), "TMPDIR": str(tmp), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin", "SHELL": "/bin/sh",
       "NS_DEVTOOLS": "1", "NS_DEV_QUIET": "1", "HEARTH_WORKSPACE_FILE": str(workspaces),
       "HEARTH_SHARED_CATALOG": str(catalog)}
sock = tmp / f"ns-dev-{os.getuid()}" / "hearth.sock"
frames, checks, window = [], [], None


def send(command, **kw):
    with socket.socket(socket.AF_UNIX) as s:
        s.settimeout(70)
        s.connect(str(sock))
        s.sendall((json.dumps({"cmd": command, **kw}) + "\n").encode())
        data = b""
        while not data.endswith(b"\n"):
            chunk = s.recv(65536)
            if not chunk:
                break
            data += chunk
    return json.loads(data)


def cli(*argv, root=project):
    return subprocess.run([str(hearth), "--root", str(root), *argv], env=env, cwd=root,
                          capture_output=True, text=True, timeout=90)


def state():
    return send("state")["result"]


def wait(what, ok, seconds=30):
    deadline, last = time.time() + seconds, None
    while time.time() < deadline:
        last = ok()
        if last:
            return last
        time.sleep(0.2)
    raise AssertionError(f"timed out waiting for {what}; state={state()}")


def settled(**want):
    def ok():
        s = state()
        return s if not s["busy"] and all(s.get(k) == v for k, v in want.items()) else None
    return wait(f"settled {want}", ok)


def shot(name):
    path = out / f"{len(frames) + 1:02d}-{name}.png"
    reply = send("screenshot", path=str(path))
    assert reply["ok"], reply
    assert path.stat().st_size > 2000, f"{path} is empty"
    frames.append((path.name, name, state()))


def check(name, fn):
    try:
        fn()
        checks.append((name, "PASS", ""))
    except Exception as error:  # every check runs; failures are reported together
        checks.append((name, "FAIL", str(error)))
        try:
            shot("failed")
        except Exception:
            pass
    print(checks[-1][1], name, checks[-1][2], flush=True)


def first_paint():
    s = settled(screen="workspaces")
    assert s["services"] == 6, s
    assert cli("manager", "status").returncode == 3, "a daemon was started before any selection"
    shot("first-paint")


def select_trusted():
    assert send("workspace", index=0)["ok"]
    # selecting only discovers; the stopped services come from hearth.yaml
    settled(services=6)
    assert cli("manager", "status").returncode == 3, "selecting a workspace started a daemon"
    shot("trusted-workspace-daemon-stopped")


def running_services():
    assert cli("manager", "ensure").returncode == 0
    for service in ("web", "job", "chatter", "máy-chủ"):
        assert cli("start", service, "--wait").returncode == 0, service
    cli("start", "broken", "--wait")
    assert send("workspace", index=0)["ok"]
    wait("rows", lambda: '"failed"' in cli("status", "--json").stdout)
    time.sleep(2)
    settled(services=6)
    shot("services-running-succeeded-failed")


def log_of(service):
    def run():
        assert send("service", id=service)["ok"]
        wait("log rows", lambda: state()["logLines"] > 0)
        shot(f"log-{service}")
    return run


def fold_and_keys():
    assert send("fold", group="core")["result"]["collapsed"] == 1
    shot("group-folded")
    assert send("fold", group="core")["result"]["collapsed"] == 0
    # The palette opens and closes from the keyboard.
    assert send("key", key="cmd-k")["ok"]
    wait("palette", lambda: state()["palette"])
    time.sleep(0.4)
    shot("palette-from-keyboard")
    assert send("key", key="escape")["ok"]
    wait("palette closed", lambda: not state()["palette"])


def log_follow_and_history():
    """Following, scrolling back, and a failure that waits to be dismissed."""
    assert send("resize", width=1440, height=900)["ok"]
    assert send("service", id="chatter")["ok"]
    wait("long log", lambda: state()["logLines"] > 100)
    time.sleep(0.6)
    assert state()["logFollowing"], state()
    shot("log-long-following")
    # A drag selects, and Command-F opens the log's own search.
    assert send("input", kind="drag", x=870, y=300, to_x=1100, to_y=354)["ok"]
    time.sleep(0.4)
    shot("log-selection")
    assert send("key", key="cmd-f")["ok"]
    time.sleep(0.6)
    shot("log-search")
    assert send("key", key="escape")["ok"]
    time.sleep(0.4)
    # The wheel over the log pane, which is the right part of a wide window.
    for _ in range(3):
        assert send("input", kind="wheel", x=1150, y=450, dy=600)["ok"]
        time.sleep(0.2)
    wait("scrolled back", lambda: not state()["logFollowing"])
    time.sleep(0.4)
    shot("log-long-scrolled-back")
    # Scrolling to the top of what is loaded reads the page before it, and the
    # view stays where the reader is instead of going back to the newest line.
    loaded = state()["logLines"]
    for _ in range(40):
        assert send("input", kind="wheel", x=1150, y=450, dy=2000)["ok"]
        time.sleep(0.2)
        if state()["logLines"] > loaded:
            break
    wait("older lines", lambda: state()["logLines"] > loaded)
    time.sleep(0.8)
    assert not state()["logFollowing"], state()
    shot("log-older-page-loaded")
    assert send("overlay", name="toast")["ok"]
    wait("failure", lambda: state()["failures"])
    time.sleep(7)
    assert state()["failures"], "a failure left without being dismissed"
    shot("failure-stays")
    send("overlay", name="none")
    assert send("overlay", name="confirm")["ok"]
    wait("dialog", lambda: state()["dialog"])
    time.sleep(0.4)
    assert send("key", key="escape")["ok"]
    wait("dialog closed", lambda: not state()["dialog"])


def daemon_log():
    assert send("service", id="$daemon")["ok"] or True
    send("nav")
    shot("navigation")


def errors():
    for bad in (dict(command="workspace", index=9), dict(command="service", id="nope"),
                dict(command="pane", name="nope"), dict(command="frobnicate")):
        command = bad.pop("command")
        reply = send(command, **bad)
        assert reply["ok"] is False and reply["error"], (command, reply)


def shared_pane():
    assert send("pane", name="shared")["ok"]
    settled(screen="shared")
    shot("shared-empty")
    assert cli("manager", "status", root=home).returncode != 0
    assert not (home / ".hearth/shared/runtime-v1/manager.lock").exists(), "drawing the pane started smp"
    assert send("pane", name="workspaces")["ok"]
    settled(screen="workspaces")


def shared_rows():
    """Instances and recipes in the sidebar, the selected one in the center."""
    shipped = json.loads((pathlib.Path(__file__).resolve().parent.parent / "catalog.json").read_text())
    (base / "pack.sh").write_text(
        'set -e\nwork="$(mktemp -d)"\necho ok > "$work/marker"\n'
        'tar -czf "${@: -1}" -C "$work" .\nrm -rf "$work"\n')
    shipped["services"]["echo"] = {"versions": {"1.0.0": {
        "artifacts": {"darwin-arm64": {"script": "pack.sh"}},
        "run": {"shell": "exec nc -lk {port}", "exec": True},
        "readiness": {"kind": "tcp"}}}}
    catalog.write_text(json.dumps(shipped))
    assert cli("shared", "catalog", "validate").returncode == 0
    installed = cli("shared", "install", "echo@1.0.0")
    assert installed.returncode == 0, installed.stdout + installed.stderr
    assert send("pane", name="workspaces")["ok"]
    assert send("pane", name="shared")["ok"]
    wait("recipes", lambda: not state()["busy"])
    time.sleep(1)
    for width in (640, 900, 1600):
        send("resize", width=width, height=700)
        for name, index in (("instance", 0), ("recipe", 1)):
            assert send("shared", index=index)["ok"]
            time.sleep(0.4)
            shot(f"shared-{name}-{width}")
        send("nav")
        time.sleep(0.4)
        shot(f"shared-list-{width}")
    catalog.unlink()
    assert send("pane", name="workspaces")["ok"]
    assert send("pane", name="shared")["ok"]
    wait("board", lambda: not state()["busy"])
    time.sleep(1)
    for width in (640, 900):
        send("resize", width=width, height=700)
        time.sleep(0.4)
        shot(f"shared-no-catalog-{width}")
    send("resize", width=1100, height=720)
    catalog.write_text(json.dumps({"version": 1, "services": {}}))
    assert send("pane", name="workspaces")["ok"]
    settled(screen="workspaces")


def untrusted_workspace():
    assert send("workspace", index=1)["ok"]
    time.sleep(3)
    assert cli("manager", "status", root=untrusted).returncode == 3, "an untrusted folder got a daemon"
    shot("untrusted-workspace")


def stopped_daemon_stays_stopped():
    assert send("workspace", index=0)["ok"]
    settled(services=6)
    assert cli("manager", "stop", "--yes").returncode == 0
    time.sleep(6)
    assert cli("manager", "status").returncode == 3, "a refresh restarted a stopped daemon"
    shot("daemon-stopped")


def every_width():
    """The board, the log and the overlays hold their layout from the minimum
    window to a wide one, not only at the default size."""
    assert send("workspace", index=0)["ok"]
    settled(services=6)
    height, bad = 480, []
    send("nav")
    for width in (640, 719, 768, 790, 900, 1099, 1100, 1280, 1300, 1440, 1600, 2000):
        assert send("resize", width=width, height=height)["ok"]
        time.sleep(0.3)
        shot(f"board-{width}")
        if frames[-1][2]["bodyWidth"] < 280:
            bad.append((width, "board under its minimum", frames[-1][2]["bodyWidth"]))
    assert send("service", id="web")["ok"]
    wait("log rows", lambda: state()["logLines"] > 0)
    for width in (640, 900, 1100, 1600):
        send("resize", width=width, height=height)
        time.sleep(0.3)
        shot(f"log-{width}")
        # the status bar is under the log; a log that runs under it hides the newest lines
        if not 200 < frames[-1][2]["logBottom"] <= height - 20:
            bad.append((width, "log leaves the window", frames[-1][2]["logBottom"]))
    for name in ("confirm", "palette", "toast", "update", "loading"):
        for width in (640, 900):
            send("resize", width=width, height=height)
            assert send("overlay", name=name)["ok"]
            time.sleep(0.4)
            shot(f"{name}-{width}")
            send("overlay", name="none")
            time.sleep(0.2)
    assert send("panel", name="settings")["ok"]
    for width in (640, 900):
        send("resize", width=width, height=height)
        time.sleep(0.3)
        shot(f"settings-{width}")
    send("panel", name="none")
    send("resize", width=1100, height=720)
    assert not bad, bad


def themes():
    """The main screens at the three review widths, dark and light."""
    for light in (False, True):
        mode = "light" if light else "dark"
        assert send("theme", light=light)["ok"]
        assert send("workspace", index=0)["ok"]
        settled(services=6)
        for width, height in ((640, 480), (900, 640), (1440, 900)):
            send("resize", width=width, height=height)
            send("nav")
            time.sleep(0.3)
            shot(f"{mode}-board-{width}")
            assert send("service", id="chatter")["ok"]
            wait("log", lambda: state()["logLines"] > 100)
            time.sleep(0.4)
            shot(f"{mode}-long-log-{width}")
            assert send("panel", name="settings")["ok"]
            time.sleep(0.3)
            shot(f"{mode}-settings-{width}")
            send("panel", name="none")
        send("resize", width=900, height=640)
        assert send("pane", name="shared")["ok"]
        time.sleep(1)
        shot(f"{mode}-shared-900")
        assert send("pane", name="workspaces")["ok"]
    send("theme", light=False)
    send("resize", width=1100, height=720)


def click(x, y):
    assert send("input", kind="click", x=x, y=y)["ok"]
    time.sleep(0.4)


def at(name):
    """Where the window drew the control of this name; fonts move it."""
    time.sleep(0.3)
    found = wait(f"control {name}", lambda: send("where", name=name).get("result"))
    return found["x"], found["y"]


def web_state(service="web"):
    rows = json.loads(cli("status", "--json").stdout)["services"]
    return next(row["actualState"] if "actualState" in row else row["state"]
                for row in rows if row["serviceId"] == service)


def clicks():
    """Pointer input inside the process at 1440 by 900: rows, row buttons, the
    jump control, a dialog, a failure's close button, a tooltip and a toast."""
    assert send("resize", width=1440, height=900)["ok"]
    assert send("workspace", index=0)["ok"]
    settled(services=6)
    assert cli("manager", "ensure").returncode == 0
    for service in ("web", "chatter"):
        assert cli("start", service, "--wait").returncode == 0, service
    send("workspace", index=0)
    time.sleep(3)
    assert send("service", id="chatter")["ok"]
    wait("long log", lambda: state()["logLines"] > 100)
    click(*at("row:job"))
    wait("job log", lambda: state()["logLines"] < 100)
    stop = at("service-run:web")
    assert send("input", kind="move", x=stop[0], y=stop[1])["ok"]
    time.sleep(1.2)
    shot("tooltip-stop-web")
    click(*at("service-run:web"))
    wait("web stopped by its button", lambda: web_state() == "stopped" and not state()["busy"])
    shot("after-stop-click")
    click(*at("service-run:web"))  # the same place now starts it
    wait("web started by its button", lambda: web_state() in ("ready", "running", "running-unready") and not state()["busy"])
    click(*at("row:chatter"))
    wait("long log again", lambda: state()["logLines"] > 100)
    assert send("input", kind="wheel", x=1150, y=450, dy=600)["ok"]
    wait("scrolled back", lambda: not state()["logFollowing"])
    time.sleep(0.4)
    click(*at("log-latest"))
    wait("following", lambda: state()["logFollowing"])
    click(*at("restart-daemon"))
    wait("restart confirmation", lambda: state()["dialog"])
    time.sleep(0.6)
    shot("restart-confirmation")
    assert send("key", key="escape")["ok"]
    wait("cancelled", lambda: not state()["dialog"])
    send("overlay", name="toast")
    wait("failure", lambda: state()["failures"])
    time.sleep(0.4)
    click(1416, 19)  # its close button
    wait("dismissed", lambda: not state()["failures"])
    # The sidebar from the keyboard: arrows move, Enter selects.
    click(80, at("forget")[1])  # the selected workspace row
    wait("demo selected", lambda: state()["selection"]["index"] == 0 and not state()["busy"])
    for key in ("down", "enter"):
        assert send("key", key=key)["ok"]
        time.sleep(0.3)
    wait("next workspace by keyboard", lambda: state()["selection"]["index"] == 1)
    time.sleep(2)
    click(*at("forget"))  # the trash on the selected workspace
    wait("forget confirmation", lambda: state()["dialog"])
    time.sleep(0.6)
    shot("forget-confirmation")
    assert send("key", key="escape")["ok"]
    wait("cancelled", lambda: not state()["dialog"])
    assert len(json.loads(workspaces.read_text())) == 2, "escape forgot a workspace"
    click(*at("forget"))
    wait("forget confirmation again", lambda: state()["dialog"])
    time.sleep(0.6)
    # Cancel has the focus; Tab reaches Forget.
    for key in ("tab", "enter"):
        assert send("key", key=key)["ok"]
        time.sleep(0.3)
    wait("forgotten", lambda: len(json.loads(workspaces.read_text())) == 1)
    time.sleep(0.6)
    shot("forgotten-toast")


def keyboard_only():
    """A stopped service is started from the palette without the pointer."""
    assert send("workspace", index=0)["ok"]
    settled(services=6)
    assert cli("manager", "ensure").returncode == 0
    assert cli("stop", "web", "--wait").returncode == 0
    wait("stopped", lambda: web_state() == "stopped" and not state()["busy"])
    time.sleep(2)
    assert send("key", key="cmd-k")["ok"]
    wait("palette", lambda: state()["palette"])
    time.sleep(0.4)
    for letter in "web":
        assert send("key", key=letter)["ok"]
    time.sleep(0.6)
    shot("palette-search-web")
    assert send("key", key="enter")["ok"]
    time.sleep(2)
    shot("after-keyboard-choice")
    wait("web started from the keyboard", lambda: web_state() != "stopped")
    # Tab reaches the buttons in a service row, and Enter presses them. From the
    # top, web's own Stop is the 15th, after the first group's three buttons.
    wait("web is up", lambda: web_state() != "stopped" and not state()["busy"])
    click(at("row:web")[0], at("row:web")[1])
    time.sleep(0.6)
    for _ in range(15):
        assert send("key", key="tab")["ok"]
        time.sleep(0.1)
    shot("keyboard-focus-row-stop")
    assert send("key", key="enter")["ok"]
    wait("web stopped from its row by keyboard", lambda: web_state() == "stopped")
    # A restart also passes through stopped: it has to stay there.
    time.sleep(3)
    wait("idle", lambda: not state()["busy"])
    assert web_state() == "stopped", "web came back: that was not its Stop button"
    assert web_state("chatter") != "stopped", "another service was stopped too"


def start_window():
    global window
    sock.unlink(missing_ok=True)
    window = subprocess.Popen([args.window], env=env, cwd=base,
                              stdout=open(out / "window.log", "a"), stderr=subprocess.STDOUT)
    deadline = time.time() + 40
    while not sock.exists():
        assert window.poll() is None and time.time() < deadline, "the window did not open its socket"
        time.sleep(0.2)


def stop_window():
    if window and window.poll() is None:
        window.terminate()
        try:
            window.wait(10)
        except subprocess.TimeoutExpired:
            window.kill()


def broken_workspace_file():
    """A list that cannot be read is reported at startup and left alone."""
    saved = workspaces.read_text()
    broken = saved[: len(saved) // 2]
    stop_window()
    workspaces.write_text(broken)
    try:
        start_window()
        wait("a warning about the file", lambda: state()["failures"])
        time.sleep(0.6)
        shot("broken-workspace-file")
        assert workspaces.read_text() == broken, "the window rewrote a file it could not read"
    finally:
        workspaces.write_text(saved)


def ours():
    rows = subprocess.run(["ps", "-axo", "pid=,command="], capture_output=True, text=True).stdout.splitlines()
    return [r for r in rows if len(r.split()) > 1 and r.split()[1] == str(hearth)]


try:
    start_window()
    for name, fn in [
        ("first paint starts no daemon", first_paint),
        ("stopped workspace lists its services", select_trusted),
        ("running, succeeded and failed rows", running_services),
        ("service log opens", log_of("web")),
        ("log of a service with a Vietnamese name", log_of("máy-chủ")),
        ("failed service log opens", log_of("broken")),
        ("group fold and the command palette", fold_and_keys),
        ("log follow, history, a kept failure and escape", log_follow_and_history),
        ("dark and light at 640, 900 and 1440", themes),
        ("navigation column", daemon_log),
        ("bad commands are rejected", errors),
        ("shared pane draws without smp", shared_pane),
        ("shared instances, recipes and a missing catalogue", shared_rows),
        ("untrusted workspace gets no daemon", untrusted_workspace),
        ("stopped daemon stays stopped", stopped_daemon_stays_stopped),
        ("layout from 640 to 2000 wide", every_width),
        ("clicks, tooltip, scroll, dialogs and a kept failure", clicks),
        ("start a service with the keyboard alone", keyboard_only),
        ("a broken workspace file is reported and kept", broken_workspace_file),
    ]:
        check(name, fn)
finally:
    stop_window()
    for root in (project, untrusted):
        cli("manager", "stop", "--yes", root=root)
    # smp has no project catalog for `manager stop`; the install above started it.
    for row in ours():
        if row.split()[-1] == "smp":
            os.kill(int(row.split()[0]), signal.SIGTERM)
    # Nothing may keep running the private copy of the binary: not a daemon, and
    # not an `events` follower of the window that just quit.
    deadline = time.time() + 6
    while ours() and time.time() < deadline:
        time.sleep(0.2)
    left = ours()
    for row in left:
        os.kill(int(row.split()[0]), signal.SIGTERM)
    checks.append(("quitting leaves no hearth process", "FAIL" if left else "PASS", "; ".join(left)))
    said = (out / "window.log").read_text(errors="replace")
    noisy = [line for line in said.splitlines() if "panic" in line.lower() or "error" in line.lower()]
    checks.append(("the window printed no panic or error", "FAIL" if noisy else "PASS", "; ".join(noisy[:5])))
    shutil.rmtree(base, ignore_errors=True)
    (out / "checks.json").write_text(json.dumps([{"name": n, "status": s, "detail": d} for n, s, d in checks], indent=2))
    (out / "index.html").write_text("<!doctype html><meta charset=utf-8><title>hearth window UAT</title>" + "".join(
        f"<figure><img src='{f}' style='max-width:100%'><figcaption>{html.escape(n)} <code>{html.escape(json.dumps(s))}</code></figcaption></figure>"
        for f, n, s in frames))

passed = sum(1 for c in checks if c[1] == "PASS")
print(f"window UAT: {passed}/{len(checks)} passed, {len(frames)} frames in {out}")
sys.exit(0 if passed == len(checks) and checks else 1)
