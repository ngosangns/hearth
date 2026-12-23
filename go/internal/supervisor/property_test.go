package supervisor

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// Signalling a tree may reach the tree and groups the tree itself created,
// never anything else in a group it only shares.
func TestPropertySignalScope(t *testing.T) {
	seed, runs := formalEnv("HEARTH_FORMAL_SEED", 1), formalEnv("HEARTH_FORMAL_RUNS", 500)*4
	for run := uint64(0); run < runs; run++ {
		rng := rand.New(rand.NewPCG(seed+run, 1))
		process := newFakeProcAdapter()
		var rows []PsTreeRow
		n := 3 + rng.IntN(10)
		for i := 0; i < n; i++ {
			pid := int64(100 + i)
			ppid := int64(1)
			if i > 0 && rng.IntN(3) > 0 {
				ppid = int64(100 + rng.IntN(i))
			}
			// own group, a group of an earlier process, or a group whose
			// leader is gone
			pgid := []int64{pid, int64(100 + rng.IntN(i+1)), 50}[rng.IntN(3)]
			process.insertAlive(pid, "x", "s"+itoa(pid))
			process.mu.Lock()
			r := process.state.alive[pid]
			r.Pgid = pgid
			process.state.alive[pid] = r
			process.state.parents[pid] = ppid
			process.mu.Unlock()
			rows = append(rows, PsTreeRow{Pid: pid, Ppid: ppid, Pgid: pgid, StartIdentity: "s" + itoa(pid)})
		}
		root := rows[rng.IntN(len(rows))]
		tree := BuildProcessTree(rows, root.Pid, root.StartIdentity)
		inTree := map[int64]bool{}
		led := map[int64]bool{}
		for _, e := range tree {
			inTree[e.Pid] = true
			if e.Pid == e.Pgid {
				led[e.Pgid] = true
			}
		}
		s := &ProcessSupervisor{options: SupervisorOptions{Process: process}}
		s.signalVerifiedMembers(tree, root.Pgid, SignalKill, true)
		for _, r := range rows {
			killed := !process.isAlive(r.Pid)
			if killed && !inTree[r.Pid] && !led[r.Pgid] {
				t.Fatalf("seed %d: killed %d outside tree of %d (rows %+v)", seed+run, r.Pid, root.Pid, rows)
			}
			if !killed && inTree[r.Pid] {
				t.Fatalf("seed %d: tree member %d of %d survived (rows %+v)", seed+run, r.Pid, root.Pid, rows)
			}
		}
	}
}

// A tree is built only from a leader whose start time still matches, and it
// only holds that leader, its descendants and its own group.
func FuzzPsTables(f *testing.F) {
	f.Add("  10     1    10 Mon Jan  1 00:00:00 2024\n  11    10    10 Mon Jan  1 00:00:01 2024\n", int64(10))
	f.Add("10 1 10 Mon Jan  1 00:00:00 2024 hearth daemon --root /a b\n", int64(10))
	f.Fuzz(func(t *testing.T, table string, leader int64) {
		if !utf8.ValidString(table) {
			return
		}
		rows := ParsePsTreeRows(table)
		for _, e := range BuildProcessTree(rows, leader, "Mon Jan  1 00:00:00 2024") {
			if !slices.ContainsFunc(rows, func(r PsTreeRow) bool { return r.Pid == e.Pid }) {
				t.Fatalf("pid %d is not in the table", e.Pid)
			}
		}
		if len(BuildProcessTree(rows, leader, "never")) != 0 {
			t.Fatal("walked a tree from a leader with another start time")
		}
		ParsePsAliveRows(table)
		ParsePsCommandRows(table)
		ParseLsofCwdMap(table)
	})
}

// Only a hearth daemon command line is taken for one, and the root it names is
// read out of that command line, never invented.
func FuzzDaemonCommandLine(f *testing.F) {
	f.Add("/x/hearth _spawn2 daemon --root /a b")
	f.Add("hearth --root /a daemon")
	f.Add("hearth logs --root /a --daemon")
	f.Fuzz(func(t *testing.T, command string) {
		root := projectDaemonRoot(command)
		if root == nil {
			return
		}
		exe := CommandArgv0(command)
		if *root == "" || !isHearthBinaryName(fileName(exe)) || !strings.Contains(command, *root) || !strings.Contains(command, "daemon") {
			t.Fatalf("%q -> %q", command, *root)
		}
	})
}
