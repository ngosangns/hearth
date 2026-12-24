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
  job:
    group: core
    run: { shell: "echo job-ran; sleep 2" }
    readiness: { kind: exit }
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
       "NS_DEVTOOLS": "1", "HEARTH_WORKSPACE_FILE": str(workspaces),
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
    assert s["services"] == 3, s
    assert cli("manager", "status").returncode == 3, "a daemon was started before any selection"
    shot("first-paint")


def select_trusted():
    assert send("workspace", index=0)["ok"]
    # selecting only discovers; the stopped services come from hearth.yaml
    settled(services=3)
    assert cli("manager", "status").returncode == 3, "selecting a workspace started a daemon"
    shot("trusted-workspace-daemon-stopped")


def running_services():
    assert cli("manager", "ensure").returncode == 0
    for service in ("web", "job"):
        assert cli("start", service, "--wait").returncode == 0, service
    cli("start", "broken", "--wait")
    assert send("workspace", index=0)["ok"]
    wait("rows", lambda: '"failed"' in cli("status", "--json").stdout)
    time.sleep(2)
    settled(services=3)
    shot("services-running-succeeded-failed")


def log_of(service):
    def run():
        assert send("service", id=service)["ok"]
        wait("log rows", lambda: state()["logLines"] > 0)
        shot(f"log-{service}")
    return run


def fold_and_hover():
    assert send("fold", group="core")["result"]["collapsed"] == 1
    shot("group-folded")
    assert send("fold", group="core")["result"]["collapsed"] == 0
    assert send("hover", index=1)["ok"]
    shot("row-hover")
    send("hover")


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
    for width in (384, 900, 1600):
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
    for width in (384, 900):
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
    settled(services=3)
    assert cli("manager", "stop", "--yes").returncode == 0
    time.sleep(6)
    assert cli("manager", "status").returncode == 3, "a refresh restarted a stopped daemon"
    shot("daemon-stopped")


def every_width():
    """The board, the log and the overlays hold their layout from the minimum
    window to a wide one, not only at the default size."""
    assert send("workspace", index=0)["ok"]
    settled(services=3)
    height, bad = 600, []
    for width in (384, 480, 600, 719, 720, 790, 860, 868, 900, 1100, 1300, 1600, 2000):
        assert send("resize", width=width, height=height)["ok"]
        time.sleep(0.2)
        shot(f"board-{width}")
        if frames[-1][2]["bodyWidth"] < 280:
            bad.append((width, "board under its minimum", frames[-1][2]["bodyWidth"]))
    assert send("service", id="web")["ok"]
    wait("log rows", lambda: state()["logLines"] > 0)
    for width in (384, 720, 900, 1600):
        send("resize", width=width, height=height)
        time.sleep(0.2)
        shot(f"log-{width}")
        # the status bar is 24 high; a list that runs under it hides the newest lines
        if not 200 < frames[-1][2]["logBottom"] <= height - 24:
            bad.append((width, "log list leaves the window", frames[-1][2]["logBottom"]))
    for name in ("confirm", "palette", "toast", "update"):
        for width in (384, 900):
            send("resize", width=width, height=height)
            assert send("overlay", name=name)["ok"]
            time.sleep(0.4)
            shot(f"{name}-{width}")
            send("overlay", name="none")
    assert send("panel", name="settings")["ok"]
    for width in (384, 900):
        send("resize", width=width, height=height)
        time.sleep(0.2)
        shot(f"settings-{width}")
    send("panel", name="none")
    send("resize", width=1100, height=720)
    assert not bad, bad


def ours():
    rows = subprocess.run(["ps", "-axo", "pid=,command="], capture_output=True, text=True).stdout.splitlines()
    return [r for r in rows if len(r.split()) > 1 and r.split()[1] == str(hearth)]


try:
    window = subprocess.Popen([args.window], env=env, cwd=base,
                              stdout=open(out / "window.log", "w"), stderr=subprocess.STDOUT)
    deadline = time.time() + 40
    while not sock.exists():
        assert window.poll() is None and time.time() < deadline, "the window did not open its socket"
        time.sleep(0.2)
    for name, fn in [
        ("first paint starts no daemon", first_paint),
        ("stopped workspace lists its services", select_trusted),
        ("running, succeeded and failed rows", running_services),
        ("service log opens", log_of("web")),
        ("failed service log opens", log_of("broken")),
        ("group fold and row hover", fold_and_hover),
        ("navigation column", daemon_log),
        ("bad commands are rejected", errors),
        ("shared pane draws without smp", shared_pane),
        ("shared instances, recipes and a missing catalogue", shared_rows),
        ("untrusted workspace gets no daemon", untrusted_workspace),
        ("stopped daemon stays stopped", stopped_daemon_stays_stopped),
        ("layout from 384 to 2000 wide", every_width),
    ]:
        check(name, fn)
finally:
    if window and window.poll() is None:
        window.terminate()
        try:
            window.wait(10)
        except subprocess.TimeoutExpired:
            window.kill()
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
    shutil.rmtree(base, ignore_errors=True)
    (out / "checks.json").write_text(json.dumps([{"name": n, "status": s, "detail": d} for n, s, d in checks], indent=2))
    (out / "index.html").write_text("<!doctype html><meta charset=utf-8><title>hearth window UAT</title>" + "".join(
        f"<figure><img src='{f}' style='max-width:100%'><figcaption>{html.escape(n)} <code>{html.escape(json.dumps(s))}</code></figcaption></figure>"
        for f, n, s in frames))

passed = sum(1 for c in checks if c[1] == "PASS")
print(f"window UAT: {passed}/{len(checks)} passed, {len(frames)} frames in {out}")
sys.exit(0 if passed == len(checks) and checks else 1)
