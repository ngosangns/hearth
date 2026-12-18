package supervisor

import "testing"

func withDaemonCwds(t *testing.T, cwds map[int64]string) {
	t.Helper()
	previous := livePidCwd
	livePidCwd = func(pid int64) (string, bool) {
		cwd, ok := cwds[pid]
		return cwd, ok
	}
	t.Cleanup(func() { livePidCwd = previous })
}

func TestSpawnedDaemonCommandNamesItsRoot(t *testing.T) {
	for _, command := range []string{
		"/Users/me/.local/bin/hearth _spawn2 daemon --root /work/infra",
		"/Users/me/.local/bin/hearth _spawn1 daemon --root /work/infra",
		"/Users/me/.local/bin/hearth daemon --root /work/infra",
		"/Users/me/.local/bin/hearth --root /work/infra daemon",
	} {
		root := projectDaemonRoot(command)
		if root == nil || *root != "/work/infra" {
			t.Fatalf("%q: got %v", command, root)
		}
	}
}

func TestRestartReapsTheSpawnedDaemonOfItsOwnRoot(t *testing.T) {
	processes := []LiveProcess{
		{Pid: 10, Command: "/bin/hearth _spawn2 daemon --root /work/infra"},
		{Pid: 11, Command: "/bin/hearth _spawn2 daemon --root /work/viclass"},
	}
	got := SelectDuplicateDaemons(processes, DaemonRole{Root: "/work/infra"}, 1)
	if len(got) != 1 || got[0].Pid != 10 {
		t.Fatalf("got %+v", got)
	}
}

// `hearth --root . manager restart` in one project must not take another
// project's daemon, whose `--root .` is relative to that daemon's own cwd.
func TestRelativeDaemonRootIsResolvedAgainstTheDaemonsCwdNotTheCallers(t *testing.T) {
	withDaemonCwds(t, map[int64]string{20: "/work/viclass", 21: "/work/infra"})
	processes := []LiveProcess{
		{Pid: 20, Command: "/bin/hearth _spawn2 daemon --root ."},
		{Pid: 21, Command: "/bin/hearth _spawn2 daemon --root ."},
	}
	got := SelectDuplicateDaemons(processes, DaemonRole{Root: "/work/infra"}, 1)
	if len(got) != 1 || got[0].Pid != 21 {
		t.Fatalf("got %+v", got)
	}
}

func TestRelativeDaemonRootWithUnknownCwdIsLeftAlone(t *testing.T) {
	withDaemonCwds(t, nil)
	processes := []LiveProcess{{Pid: 20, Command: "/bin/hearth _spawn2 daemon --root ."}}
	if got := SelectDuplicateDaemons(processes, DaemonRole{Root: "/work/infra"}, 1); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
