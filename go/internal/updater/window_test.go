package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type windowFake struct{ body string }

func (f windowFake) FetchLatest(context.Context) (string, error) { return "", nil }
func (f windowFake) Download(_ context.Context, _ string, dest string) error {
	return os.WriteFile(dest, []byte(f.body), 0o644)
}

func writeWindow(t *testing.T, bundle, id, version string) {
	t.Helper()
	contents := filepath.Join(bundle, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := "<dict>\n<key>CFBundleIdentifier</key><string>" + id + "</string>\n<key>CFBundleShortVersionString</key><string>" + version + "</string>\n</dict>"
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
}

func windowDocument(digest string) string {
	name := windowName + "-app-v2.0.0-darwin-arm64.zip"
	return fmt.Sprintf(`{"assets":[{"name":%q,"state":"uploaded","size":3,"digest":"sha256:%s","browser_download_url":"https://github.com/%s/releases/download/v2.0.0/%s"}]}`, name, digest, windowRepo, name)
}

// The app is only released for macOS, where the swap is one system call.
func onlyOnMac(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the window app is macOS only")
	}
}

func TestWindowUpdate(t *testing.T) {
	onlyOnMac(t)
	sum := sha256.Sum256([]byte("zip"))
	good, bad := hex.EncodeToString(sum[:]), strings.Repeat("0", 64)
	running, unpack, verify := windowRunning, windowUnpack, windowVerify
	t.Cleanup(func() { windowRunning, windowUnpack, windowVerify = running, unpack, verify })
	windowVerify = func(string) error { return nil }
	windowUnpack = func(_, dir string) error {
		writeWindow(t, filepath.Join(dir, windowDisplay+".app"), windowBundleID, "2.0.0")
		return nil
	}

	for _, c := range []struct {
		name      string
		id        string // of the installed app, empty for none
		running   bool
		check     bool
		digest    string
		code      int
		installed string
		says      string
	}{
		{"updates", windowBundleID, false, false, good, 0, "2.0.0", "updated the"},
		{"check only reports", windowBundleID, false, true, good, 0, "1.0.0", "is available (installed 1.0.0)"},
		{"refuses a bad checksum", windowBundleID, false, false, bad, 1, "1.0.0", "sha256 mismatch"},
		{"refuses a running app", windowBundleID, true, false, good, 1, "1.0.0", "is running"},
		{"says how to add it", "", false, false, good, 0, "", "install.sh"},
		{"leaves another app alone", "someone.else", false, false, good, 0, "", "install.sh"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			bundle := windowPath(home)
			if c.id != "" {
				writeWindow(t, bundle, c.id, "1.0.0")
			}
			windowRunning = func(string) bool { return c.running }
			latest := "2.0.0"
			var out, errOut bytes.Buffer
			code := finishWindow(context.Background(), updateEnv{home: home}, updateFlags{check: c.check},
				windowFake{"zip"}, windowDocument(c.digest), report{latest: &latest}, "done", &out, &errOut)
			said := out.String() + errOut.String()
			if code != c.code || !strings.Contains(said, c.says) {
				t.Fatalf("code %d, said %q", code, said)
			}
			if got, _ := installedWindow(bundle); got != c.installed {
				t.Fatalf("installed %q, want %q", got, c.installed)
			}
			left, _ := filepath.Glob(filepath.Join(home, "Applications", ".*"))
			if len(left) != 0 {
				t.Fatalf("left behind %v", left)
			}
		})
	}
}

// An update that is killed, or fails, at any step leaves an app in place.
func TestWindowIsNeverMissingDuringAnUpdate(t *testing.T) {
	onlyOnMac(t)
	sum := sha256.Sum256([]byte("zip"))
	running, unpack, verify, swap := windowRunning, windowUnpack, windowVerify, swapPaths
	t.Cleanup(func() { windowRunning, windowUnpack, windowVerify, swapPaths = running, unpack, verify, swap })
	windowRunning = func(string) bool { return false }
	windowVerify = func(string) error { return nil }
	windowUnpack = func(_, dir string) error {
		writeWindow(t, filepath.Join(dir, windowDisplay+".app"), windowBundleID, "2.0.0")
		return nil
	}
	bundle := windowPath(t.TempDir())
	writeWindow(t, bundle, windowBundleID, "1.0.0")
	asset := &windowAsset{name: "app.zip", sha256: hex.EncodeToString(sum[:]), size: 3}

	swapPaths = func(string, string) error { return os.ErrPermission }
	if err := replaceWindow(context.Background(), windowFake{"zip"}, bundle, asset, "2.0.0"); err == nil {
		t.Fatal("a failed swap reported success")
	}
	if got, _ := installedWindow(bundle); got != "1.0.0" {
		t.Fatalf("after a failed swap the app is %q, want 1.0.0", got)
	}

	swapPaths = swap
	stop, missing := make(chan struct{}), make(chan int)
	go func() {
		count := 0
		for {
			select {
			case <-stop:
				missing <- count
				return
			default:
				if _, err := os.Lstat(bundle); err != nil {
					count++
				}
			}
		}
	}()
	for range 100 {
		if err := replaceWindow(context.Background(), windowFake{"zip"}, bundle, asset, "2.0.0"); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if count := <-missing; count > 0 {
		t.Fatalf("the app was missing %d times", count)
	}
	if got, _ := installedWindow(bundle); got != "2.0.0" {
		t.Fatalf("installed %q", got)
	}
}
