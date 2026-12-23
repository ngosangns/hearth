package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRelease serves one release whose asset is a shell script printing its version.
type fakeRelease struct {
	version string
	body    []byte
	fetch   error
	edit    func(release, asset map[string]any)
	during  func() // runs while the asset is downloading
}

func release(version string) *fakeRelease {
	return &fakeRelease{version: version, body: []byte("#!/bin/sh\necho hearth " + version + "\n")}
}

func (f *fakeRelease) FetchLatest(context.Context) (string, error) {
	if f.fetch != nil {
		return "", f.fetch
	}
	sum := sha256.Sum256(f.body)
	tag := "v" + f.version
	asset := map[string]any{
		"name": "hearth-" + tag, "state": "uploaded", "size": len(f.body),
		"digest":               "sha256:" + hex.EncodeToString(sum[:]),
		"browser_download_url": fmt.Sprintf("https://github.com/ngosangns/hearth/releases/download/%s/hearth-%s", tag, tag),
	}
	doc := map[string]any{"tag_name": tag, "draft": false, "prerelease": false, "assets": []any{asset}}
	if f.edit != nil {
		f.edit(doc, asset)
	}
	out, err := json.Marshal(doc)
	return string(out), err
}

func (f *fakeRelease) Download(_ context.Context, _ string, dest string) error {
	if f.during != nil {
		f.during()
	}
	return os.WriteFile(dest, f.body, 0o600)
}

type install struct {
	t         *testing.T
	home      string
	link, dir string
}

// installed lays out what `task install` writes for version.
func installed(t *testing.T, version string) install {
	t.Helper()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	l := layoutFromHome(home)
	for _, d := range []string{l.dir, filepath.Dir(l.link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	i := install{t: t, home: home, link: l.link, dir: l.dir}
	i.write("hearth-"+version, "old "+version)
	if err := os.Symlink("../share/hearth/bin/hearth-"+version, l.link); err != nil {
		t.Fatal(err)
	}
	return i
}

func (i install) write(name, content string) {
	if err := os.WriteFile(filepath.Join(i.dir, name), []byte(content), 0o755); err != nil {
		i.t.Fatal(err)
	}
}

func (i install) files() string {
	entries, _ := os.ReadDir(i.dir)
	var names []string
	for _, e := range entries {
		if e.Name() != ".update.lock" {
			names = append(names, e.Name())
		}
	}
	return strings.Join(names, " ")
}

func (i install) target() string {
	target, _ := os.Readlink(i.link)
	return filepath.Base(target)
}

func (i install) update(current string, transport ReleaseTransport, args ...string) (int, string) {
	i.t.Helper()
	supported := true
	var out bytes.Buffer
	exe := i.link
	if resolved, err := filepath.EvalSymlinks(i.link); err == nil {
		exe = resolved
	}
	err := Run(context.Background(), Options{
		Args: args, Version: current, Home: i.home, CurrentExe: exe,
		PlatformSupported: &supported, Transport: transport, Stdout: &out, Stderr: &out,
	})
	return ExitCode(err), out.String()
}

func TestUpgradeSwapsTheLinkAndKeepsOnePreviousVersion(t *testing.T) {
	i := installed(t, "1.0.0")
	i.write("hearth-0.9.0", "older")
	os.Symlink("hearth", filepath.Join(filepath.Dir(i.link), "hearthd"))
	code, out := i.update("1.0.0", release("1.1.0"))
	if code != 0 || !strings.Contains(out, "updated hearth to 1.1.0") || !strings.Contains(out, "manager restart") {
		t.Fatal(code, out)
	}
	if i.target() != "hearth-1.1.0" || i.files() != "hearth-1.0.0 hearth-1.1.0" {
		t.Fatal(i.target(), i.files())
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(i.link), "hearthd")); err == nil {
		t.Fatal("legacy hearthd link kept")
	}
}

func TestUpgradeNeverDowngradesAndReinstallsOnlyWithForce(t *testing.T) {
	i := installed(t, "2.0.0")
	for _, c := range []struct {
		latest, want string
		args         []string
	}{
		{"2.0.0", "already up to date", nil},
		{"1.0.0", "newer than the latest", nil},
		{"1.0.0", "newer than the latest", []string{"--force"}},
		{"3.0.0", "is available", []string{"--check"}},
	} {
		code, out := i.update("2.0.0", release(c.latest), c.args...)
		if code != 0 || !strings.Contains(out, c.want) || i.target() != "hearth-2.0.0" || i.files() != "hearth-2.0.0" {
			t.Fatal(c, code, out, i.files())
		}
	}
	code, out := i.update("2.0.0", release("2.0.0"), "--force")
	if code != 0 || !strings.Contains(out, "reinstalled hearth 2.0.0") || i.target() != "hearth-2.0.0" {
		t.Fatal(code, out)
	}
	code, out = i.update("2.0.0", release("2.1.0"), "--check", "--json")
	var report map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || report["updateAvailable"] != true || report["latest"] != "2.1.0" {
		t.Fatal(code, out)
	}
}

func TestUpgradeKeepsTheOldInstallOnAnyFailure(t *testing.T) {
	for name, c := range map[string]struct {
		make func(i install) *fakeRelease
		want string
	}{
		"rate limit": {func(install) *fakeRelease { r := release("1.1.0"); r.fetch = &FetchError{Status: 403}; return r }, "rate limit"},
		"http":       {func(install) *fakeRelease { r := release("1.1.0"); r.fetch = &FetchError{Status: 500}; return r }, "HTTP 500"},
		"draft": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.edit = func(d, _ map[string]any) { d["draft"] = true }
			return r
		}, "draft"},
		"foreign url": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.edit = func(_, a map[string]any) { a["browser_download_url"] = "https://example.com/hearth" }
			return r
		}, "download url must be"},
		"digest": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.edit = func(_, a map[string]any) { a["digest"] = "sha256:" + strings.Repeat("0", 64) }
			return r
		}, "sha256 mismatch"},
		"size": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.edit = func(_, a map[string]any) { a["size"] = 1 }
			return r
		}, "size mismatch"},
		"wrong version": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.body = []byte("#!/bin/sh\necho hearth 9.9.9\n")
			return r
		}, "smoke test printed"},
		"crashes": {func(install) *fakeRelease {
			r := release("1.1.0")
			r.body = []byte("#!/bin/sh\nexit 4\n")
			return r
		}, "smoke test failed"},
		"link replaced meanwhile": {func(i install) *fakeRelease {
			r := release("1.1.0")
			r.during = func() {
				os.Remove(i.link)
				os.Symlink("../share/hearth/bin/hearth-1.0.0", i.link)
				os.Symlink("x", i.link+".keep")
			}
			return r
		}, "install path changed"},
	} {
		t.Run(name, func(t *testing.T) {
			i := installed(t, "1.0.0")
			code, out := i.update("1.0.0", c.make(i))
			// A filesystem may hand the replaced link the same inode back.
			if name == "link replaced meanwhile" && code == 0 {
				t.Skip("inode reused")
			}
			if code != 1 || !strings.Contains(out, c.want) {
				t.Fatal(code, out)
			}
			if i.target() != "hearth-1.0.0" || i.files() != "hearth-1.0.0" {
				t.Fatal("install changed:", i.target(), i.files())
			}
		})
	}
}

func TestUpgradeRefusesWhatItDoesNotOwn(t *testing.T) {
	supported, unsupported := true, false
	home := t.TempDir()
	for name, c := range map[string]struct {
		exe, version, want string
		platform           *bool
	}{
		"elsewhere":  {"/usr/local/bin/hearth", "1.0.0", "only replaces", &supported},
		"app bundle": {"/Applications/Hearth.app/Contents/MacOS/hearth", "1.0.0", "inside a Hearth.app", &supported},
		"dev build":  {"/x/hearth", "0.0.0-dev", "not X.Y.Z", &supported},
		"platform":   {"/x/hearth", "1.0.0", "darwin-arm64 only", &unsupported},
	} {
		var out bytes.Buffer
		err := Run(context.Background(), Options{
			Version: c.version, Home: home, CurrentExe: c.exe, PlatformSupported: c.platform,
			Transport: release("1.1.0"), Stdout: &out, Stderr: &out,
		})
		if ExitCode(err) != 1 || !strings.Contains(out.String(), c.want) {
			t.Error(name, out.String())
		}
	}
}

func TestUpgradeFromARegularFileAtTheLink(t *testing.T) {
	i := installed(t, "1.0.0")
	os.Remove(i.link)
	os.WriteFile(i.link, []byte("old copy"), 0o755)
	code, out := i.update("1.0.0", release("1.1.0"))
	if code != 0 || i.target() != "hearth-1.1.0" {
		t.Fatal(code, out, i.files())
	}
	if !strings.Contains(i.files(), "hearth-previous-") {
		t.Fatal("the replaced file was not kept:", i.files())
	}
}

func TestOnlyOneUpgradeRunsAtATime(t *testing.T) {
	i := installed(t, "1.0.0")
	lock, err := acquireUpdateLock(i.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	code, out := i.update("1.0.0", release("1.1.0"))
	if code != 1 || !strings.Contains(out, "already running") || i.target() != "hearth-1.0.0" {
		t.Fatal(code, out)
	}
}
