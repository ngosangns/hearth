//go:build uat

// Package uat drives the built hearth binary the way a user does, inside a
// throwaway HOME, and records every terminal flow as an asciinema v2 cast.
//
//	go test -tags uat ./uat                      # casts go to a temp directory
//	HEARTH_UAT_OUT=/some/dir go test -tags uat ./uat
//
// Every daemon it starts runs a binary at a path unique to this run, so
// cleanup only ever signals processes this run created.
package uat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const version = "9.9.9"

var (
	bin    string // binary under test
	outDir string // recordings
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	work, err := os.MkdirTemp("/tmp", "hearth-uat.")
	if err != nil {
		panic(err)
	}
	work, _ = filepath.EvalSymlinks(work)
	defer os.RemoveAll(work)
	bin = filepath.Join(work, "bin", "hearth")
	args := []string{"build", "-trimpath", "-ldflags", "-X main.version=" + version, "-o", bin}
	if os.Getenv("HEARTH_UAT_COVERDIR") != "" {
		args = append(args, "-cover", "-coverpkg=../...")
	}
	build := exec.Command("go", append(args, "../cmd/hearth")...)
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build:", err)
		return 1
	}
	outDir = os.Getenv("HEARTH_UAT_OUT")
	if outDir == "" {
		outDir, _ = os.MkdirTemp("/tmp", "hearth-uat-casts.")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := m.Run()
	for _, pid := range processesRunning(bin) {
		fmt.Fprintf(os.Stderr, "uat: daemon %d outlived its test\n", pid)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		code = 1
	}
	fmt.Println("uat recordings:", outDir)
	return code
}

// processesRunning lists pids whose argv0 is path.
func processesRunning(path string) []int {
	out, _ := exec.Command("ps", "-axo", "pid=,command=").Output()
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[1] == path {
			pid, _ := strconv.Atoi(fields[0])
			pids = append(pids, pid)
		}
	}
	return pids
}

type sandbox struct {
	t     *testing.T
	home  string
	root  string
	env   []string
	mu    sync.Mutex
	cast  *os.File
	began time.Time
}

type result struct {
	code        int
	stdout, all string
}

// newSandbox makes a HOME and a project holding config (no file when empty).
func newSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "huat.")
	if err != nil {
		t.Fatal(err)
	}
	base, _ = filepath.EvalSymlinks(base)
	s := &sandbox{t: t, home: filepath.Join(base, "home"), root: filepath.Join(base, "project"), began: time.Now()}
	for _, d := range []string{s.home, s.root} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.env = []string{"HOME=" + s.home, "PATH=" + os.Getenv("PATH"), "SHELL=/bin/sh", "TERM=xterm", "TMPDIR=" + base}
	if dir := os.Getenv("HEARTH_UAT_COVERDIR"); dir != "" {
		s.env = append(s.env, "GOCOVERDIR="+dir)
	}
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	s.cast, err = os.Create(filepath.Join(outDir, name+".cast"))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(s.cast, `{"version":2,"width":120,"height":40,"title":%q}`+"\n", t.Name())
	if config != "" {
		s.write("hearth.yaml", config)
	}
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(s.root, ".hearth", "runtime-v1", "daemon.log"))
			if len(log) > 6000 {
				log = log[len(log)-6000:]
			}
			t.Logf("daemon.log:\n%s", log)
		}
		s.teardown()
		s.cast.Close()
		os.RemoveAll(base)
	})
	return s
}

func (s *sandbox) write(name, content string) {
	s.t.Helper()
	path := filepath.Join(s.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) record(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line, _ := json.Marshal([]any{time.Since(s.began).Seconds(), "o", strings.ReplaceAll(text, "\n", "\r\n")})
	s.cast.Write(append(line, '\n'))
}

func (s *sandbox) command(args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	cmd.Dir = s.root
	cmd.Env = s.env
	return cmd
}

// run executes `hearth args...` in the project directory, off a TTY.
func (s *sandbox) run(args ...string) result {
	s.t.Helper()
	s.record("$ hearth " + strings.Join(args, " ") + "\n")
	cmd := s.command(args...)
	var stdout, all syncBuffer
	cmd.Stdout = &tee{&stdout, &all}
	cmd.Stderr = &all
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		cmd.Process.Kill()
		s.t.Fatalf("hearth %v hung\n%s", args, all.String())
	}
	code := cmd.ProcessState.ExitCode()
	s.record(all.String() + fmt.Sprintf("[exit %d]\n", code))
	return result{code: code, stdout: stdout.String(), all: all.String()}
}

// exit runs a command and requires its exit code and output fragments.
func (s *sandbox) exit(code int, args []string, want ...string) result {
	s.t.Helper()
	r := s.run(args...)
	if r.code != code {
		s.t.Fatalf("hearth %s: exit %d, want %d\n%s", strings.Join(args, " "), r.code, code, r.all)
	}
	for _, w := range want {
		if !strings.Contains(r.all, w) {
			s.t.Fatalf("hearth %s: output lacks %q\n%s", strings.Join(args, " "), w, r.all)
		}
	}
	return r
}

func (s *sandbox) ok(line string, want ...string) result {
	s.t.Helper()
	return s.exit(0, strings.Fields(line), want...)
}

func (s *sandbox) fails(code int, line string, want ...string) result {
	s.t.Helper()
	return s.exit(code, strings.Fields(line), want...)
}

// json runs a command expected to succeed and decodes its stdout.
func (s *sandbox) json(line string) map[string]any {
	s.t.Helper()
	r := s.ok(line)
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		s.t.Fatalf("hearth %s: not one JSON object: %v\n%s", line, err, r.stdout)
	}
	return doc
}

// tty runs a command on a pseudo-terminal, answering the first prompt.
func (s *sandbox) tty(prompt, answer, line string) result {
	s.t.Helper()
	s.record("$ hearth " + line + "   # on a terminal\n")
	cmd := exec.Command("python3", append([]string{"-I", "-c", ptyDriver, prompt, answer, bin}, strings.Fields(line)...)...)
	cmd.Dir, cmd.Env = s.root, s.env
	out, _ := cmd.CombinedOutput()
	s.record(string(out) + fmt.Sprintf("[exit %d]\n", cmd.ProcessState.ExitCode()))
	return result{code: cmd.ProcessState.ExitCode(), all: string(out)}
}

// ptyDriver runs argv[3:] on a new pseudo-terminal and types argv[2] each time
// argv[1] shows up.
const ptyDriver = `import os,pty,select,signal,sys,time
prompt,answer,argv=sys.argv[1].encode(),sys.argv[2].encode(),sys.argv[3:]
pid,fd=pty.fork()
if pid==0:
    os.execv(argv[0],argv)
seen,answered,deadline=b"",0,time.time()+60
while time.time()<deadline:
    if not select.select([fd],[],[],0.2)[0]:
        continue
    try:
        data=os.read(fd,4096)
    except OSError:
        data=b""
    if not data:
        sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid,0)[1]))
    sys.stdout.buffer.write(data); sys.stdout.flush()
    seen+=data
    while seen.count(prompt)>answered:
        os.write(fd,answer+b"\r"); answered+=1
os.kill(pid,signal.SIGKILL)
sys.exit(124)
`

// background starts a streaming command; the returned func stops it and
// returns what it printed.
func (s *sandbox) background(line string) (output *syncBuffer, stop func()) {
	s.t.Helper()
	s.record("$ hearth " + line + " &\n")
	cmd := s.command(strings.Fields(line)...)
	output = &syncBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cmd.Process.Signal(os.Interrupt)
			done := make(chan struct{})
			go func() { cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				cmd.Process.Kill()
				<-done
			}
			s.record(output.String())
		})
	}
	s.t.Cleanup(stop)
	return output, stop
}

func (s *sandbox) rows() map[string]map[string]any {
	s.t.Helper()
	doc := s.json("status --json")
	rows := map[string]map[string]any{}
	list, _ := doc["services"].([]any)
	for _, item := range list {
		row := item.(map[string]any)
		rows[row["serviceId"].(string)] = row
	}
	return rows
}

func (s *sandbox) state(id string) string {
	s.t.Helper()
	row := s.rows()[id]
	if row == nil {
		return "absent"
	}
	v, _ := row["actualState"].(string)
	return v
}

func (s *sandbox) pid(id string) int {
	s.t.Helper()
	pid, _ := s.rows()[id]["pid"].(float64)
	return int(pid)
}

func (s *sandbox) waitState(id string, states ...string) {
	s.t.Helper()
	var last string
	eventually(s.t, func() bool {
		last = s.state(id)
		for _, want := range states {
			if last == want {
				return true
			}
		}
		return false
	}, func() string { return fmt.Sprintf("%s is %s, want %v", id, last, states) })
}

func eventually(t *testing.T, ok func() bool, why func() string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal(why())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func alive(pid int) bool { return pid > 1 && syscall.Kill(pid, 0) == nil }

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// bystander starts a process hearth does not own.
func bystander(t *testing.T, argv ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-exited
	})
	return cmd
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// teardown stops this sandbox's daemons, which stop their services.
func (s *sandbox) teardown() {
	defer s.teardownShared()
	for _, root := range []string{s.root} {
		cmd := s.command("--root", root, "manager", "stop", "--yes")
		done := make(chan struct{})
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		if cmd.Start() != nil {
			continue
		}
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			cmd.Process.Kill()
			s.t.Errorf("teardown of %s hung", root)
		}
	}
}

// teardownShared stops this HOME's shared instances and then its smp. Tests
// run one at a time, so any smp running this binary belongs to this sandbox.
func (s *sandbox) teardownShared() {
	raw, err := os.ReadFile(filepath.Join(s.home, ".hearth", "shared", "registry.json"))
	if err == nil {
		var registry struct {
			Instances map[string]struct{ Name, Version string }
		}
		json.Unmarshal(raw, &registry)
		for _, i := range registry.Instances {
			s.run("shared", "stop", i.Name+"@"+i.Version)
		}
	}
	for _, pid := range processesRunning(bin) {
		args, _ := output("ps", "-o", "command=", "-p", strconv.Itoa(pid))
		if strings.HasSuffix(strings.TrimSpace(args), " smp") {
			syscall.Kill(pid, syscall.SIGTERM)
			for i := 0; i < 100 && alive(pid); i++ {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type tee struct{ a, b *syncBuffer }

func (t *tee) Write(p []byte) (int, error) {
	t.a.Write(p)
	return t.b.Write(p)
}

func output(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return string(out), err
}

// server answers every connection with 200. http.server is avoided: on macOS
// its reverse lookup can stall startup for half a minute.
const server = `import socketserver,sys
class H(socketserver.BaseRequestHandler):
    def handle(self):
        self.request.recv(1024); self.request.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
socketserver.TCPServer.allow_reuse_address=True
socketserver.TCPServer(("127.0.0.1",int(sys.argv[1])),H).serve_forever()
`

func (s *sandbox) daemonPid() int {
	s.t.Helper()
	pid, ok := s.json("manager status --json")["pid"].(float64)
	if !ok {
		s.t.Fatal("manager status has no pid")
	}
	return int(pid)
}
