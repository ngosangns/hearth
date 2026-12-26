package supervisor

import (
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyDaemonSelection: of every process a restart might see, it signals
// only another daemon of this very project. Not itself, not a daemon of another
// project, not a CLI command and not another program.
func TestPropertyDaemonSelection(t *testing.T) {
	const root = "/w/my project"
	others := []string{"/w/my", "/w/my project2", "/w/my project/sub", "/w/other", "/w"}
	exes := []string{"hearth", "/usr/bin/hearth", "/h/.local/share/hearth/bin/hearth-0.31.0"}
	rng := rand.New(rand.NewSource(1))
	saved := livePidCwd
	defer func() { livePidCwd = saved }()
	cwds := map[int64]string{}
	livePidCwd = func(pid int64) (string, bool) { cwd, ok := cwds[pid]; return cwd, ok }

	for range 3000 {
		var processes []LiveProcess
		want := map[int64]bool{}
		self := int64(100)
		for pid := int64(1); pid <= 12; pid++ {
			at := pid*10 - 10*int64(rng.Intn(2))
			if pid == 1 {
				at = 1
			}
			if rng.Intn(6) == 0 {
				at = self
			}
			dir := root
			if rng.Intn(2) == 0 {
				dir = others[rng.Intn(len(others))]
			}
			exe := exes[rng.Intn(len(exes))]
			arg, relative := dir, rng.Intn(4) == 0
			if relative {
				arg = "."
			}
			daemon := true
			var command string
			switch rng.Intn(8) {
			case 0:
				command = exe + " daemon --root " + arg
			case 1:
				command = exe + " _spawn2 daemon --root " + arg
			case 2:
				command = exe + " --root " + arg + " daemon"
			case 3:
				command, daemon = exe+" --root "+arg+" status", false
			case 4:
				command, daemon = exe+" --root "+arg+" start daemon", false
			case 5:
				command, daemon = "/usr/bin/hearthd daemon --root "+arg, false
			case 6:
				command, daemon = "grep hearth daemon --root "+arg, false
			default:
				command, daemon = exe+" smp", false
			}
			if strings.Contains(command, " .") {
				if _, taken := cwds[at]; taken {
					continue
				}
			}
			duplicate := false
			for _, p := range processes {
				duplicate = duplicate || p.Pid == at
			}
			if duplicate {
				continue
			}
			cwds[at] = dir
			processes = append(processes, LiveProcess{Pid: at, StartIdentity: "s", Command: command})
			if daemon && dir == root && at > 1 && at != self {
				want[at] = true
			}
		}
		got := map[int64]bool{}
		for _, p := range SelectDuplicateDaemons(processes, DaemonRole{Root: root}, self) {
			got[p.Pid] = true
		}
		for _, p := range processes {
			if got[p.Pid] != want[p.Pid] {
				t.Fatalf("pid %d %q (cwd %s): selected=%v", p.Pid, p.Command, cwds[p.Pid], got[p.Pid])
			}
		}
		for pid := range cwds {
			delete(cwds, pid)
		}
	}
}
