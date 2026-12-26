// The window app: a release also carries `hearth-app-vX.Y.Z-darwin-arm64.zip`.
// `hearth update` keeps an installed ~/Applications/Hearth.app in step with
// the command, with the same checks. It never installs the app by itself.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	windowName     = "hearth"
	windowDisplay  = "Hearth"
	windowBundleID = "ai.hearth.app"
	windowRepo     = "ngosangns/hearth"
	windowHint     = "The Hearth window app is not installed. To add it: curl -fsSL https://raw.githubusercontent.com/ngosangns/hearth/main/install.sh | bash"
)

// The macOS tools, replaced by tests.
var (
	windowRunning = func(bundle string) bool {
		pattern := regexp.QuoteMeta(bundle + "/Contents/MacOS/")
		return exec.Command("pgrep", "-f", pattern).Run() == nil
	}
	windowUnpack = func(archive, dir string) error {
		return exec.Command("/usr/bin/ditto", "-x", "-k", archive, dir).Run()
	}
	windowVerify = func(bundle string) error {
		return exec.Command("/usr/bin/codesign", "--verify", "--strict", bundle).Run()
	}
)

type windowAsset struct {
	name   string
	url    string
	sha256 string
	size   uint64
}

type windowReport struct {
	Path      string `json:"path"`
	Installed string `json:"installed"`
	Updated   bool   `json:"updated"`
}

func windowPath(home string) string {
	return filepath.Join(home, "Applications", windowDisplay+".app")
}

func plistString(plist, key string) string {
	found := regexp.MustCompile(`<key>` + key + `</key>\s*<string>([^<]*)</string>`).FindStringSubmatch(plist)
	if found == nil {
		return ""
	}
	return found[1]
}

// installedWindow reads the version of the app at bundle. Another app that
// happens to have the same name is not ours and is left alone.
func installedWindow(bundle string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist"))
	if err != nil || plistString(string(raw), "CFBundleIdentifier") != windowBundleID {
		return "", false
	}
	return parseSemver(plistString(string(raw), "CFBundleShortVersionString"))
}

// findWindowAsset returns nil when the release carries no window app.
func findWindowAsset(document, version string) (*windowAsset, error) {
	var release struct {
		Assets []struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			Size   uint64 `json:"size"`
			Digest string `json:"digest"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal([]byte(document), &release); err != nil {
		return nil, errors.New("GitHub release payload is not valid JSON")
	}
	name := fmt.Sprintf("%s-app-v%s-darwin-arm64.zip", windowName, version)
	for _, asset := range release.Assets {
		if asset.Name != name {
			continue
		}
		digest, ok := parseDigest(asset.Digest)
		if asset.State != "uploaded" || asset.Size == 0 || !ok {
			return nil, fmt.Errorf("asset %s is not a complete upload with a sha256 digest", name)
		}
		expected := fmt.Sprintf("https://github.com/%s/releases/download/v%s/%s", windowRepo, version, name)
		if asset.URL != expected {
			return nil, fmt.Errorf("download url must be %s", expected)
		}
		return &windowAsset{name: name, url: asset.URL, sha256: digest, size: asset.Size}, nil
	}
	return nil, nil
}

// replaceWindow downloads, checks and swaps the app. The old one stays until
// the new one is in place.
func replaceWindow(ctx context.Context, transport ReleaseTransport, bundle string, asset *windowAsset, version string) error {
	running := fmt.Errorf("the %s app is running; quit it and run `%s update` again", windowDisplay, windowName)
	if windowRunning(bundle) {
		return running
	}
	stage, err := os.MkdirTemp(filepath.Dir(bundle), "."+windowName+"-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, asset.name)
	if err := transport.Download(ctx, asset.url, archive); err != nil {
		return errors.New(fetchMessage(err, "app download failed"))
	}
	if err := verifyFile(archive, asset.size, asset.sha256); err != nil {
		return err
	}
	if err := windowUnpack(archive, stage); err != nil {
		return fmt.Errorf("cannot unpack %s: %v", asset.name, err)
	}
	fresh := filepath.Join(stage, windowDisplay+".app")
	if got, ok := installedWindow(fresh); !ok || got != version {
		return fmt.Errorf("%s does not hold %s %s", asset.name, windowDisplay, version)
	}
	if err := windowVerify(fresh); err != nil {
		return fmt.Errorf("the signature of the downloaded app does not verify: %v", err)
	}
	if windowRunning(bundle) {
		return running
	}
	// One step, so an update that is killed leaves the old app or the new one.
	// The old one is then in the stage folder and goes with it.
	if err := swapPaths(fresh, bundle); err != nil {
		return fmt.Errorf("cannot install %s: %v; the old app is unchanged", bundle, err)
	}
	return nil
}

// removeOldStages deletes the stage folders of updates that were killed. One
// younger than a day may belong to an update that is still running.
func removeOldStages(bundle string) {
	found, _ := filepath.Glob(filepath.Join(filepath.Dir(bundle), "."+windowName+"-update-*"))
	for _, stage := range found {
		if st, err := os.Lstat(stage); err == nil && st.IsDir() && time.Since(st.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(stage)
		}
	}
}

// finishWindow ends a run whose command is at the latest release or about to be
// told about it: it reports or updates the app and prints the result.
func finishWindow(ctx context.Context, env updateEnv, flags updateFlags, transport ReleaseTransport, document string, r report, human string, out, errOut io.Writer) int {
	bundle := windowPath(env.home)
	installed, ok := installedWindow(bundle)
	if !ok {
		return succeed(out, errOut, flags.json, r, human+"\n"+windowHint)
	}
	// Only with a good app in place: before that a stage may hold the only one.
	if !flags.check {
		removeOldStages(bundle)
	}
	version := *r.latest
	asset, err := findWindowAsset(document, version)
	if err != nil {
		return fail(out, errOut, flags.json, r, err.Error())
	}
	r.app = &windowReport{Path: bundle, Installed: installed}
	older := semver.Compare("v"+installed, "v"+version) < 0
	if asset == nil || !(older || (flags.force && installed == version)) {
		return succeed(out, errOut, flags.json, r, human)
	}
	if flags.check {
		if older {
			r.updateAvailable = true
			human += fmt.Sprintf("\n%s app %s is available (installed %s)", windowDisplay, version, installed)
		}
		return succeed(out, errOut, flags.json, r, human)
	}
	if err := replaceWindow(ctx, transport, bundle, asset, version); err != nil {
		if !flags.json {
			fmt.Fprintln(out, human)
		}
		return fail(out, errOut, flags.json, r, err.Error())
	}
	r.app.Installed, r.app.Updated = version, true
	return succeed(out, errOut, flags.json, r, human+fmt.Sprintf("\nupdated the %s app to %s", windowDisplay, version))
}

// WindowNotice says once, in a terminal, how to add the app. It covers the
// users whose older command updated itself and could not say so.
func WindowNotice(errOut *os.File) {
	info, err := errOut.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return
	}
	exe, err := os.Executable()
	home := os.Getenv("HOME")
	if err != nil || home == "" {
		return
	}
	layout := layoutFromHome(home)
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return
	}
	dir, err := filepath.EvalSymlinks(layout.dir)
	if err != nil || !strings.HasPrefix(resolved, dir+string(filepath.Separator)) {
		return
	}
	if _, ok := installedWindow(windowPath(home)); ok {
		return
	}
	marker := filepath.Join(filepath.Dir(layout.dir), "window-notice")
	file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return
	}
	_ = file.Close()
	fmt.Fprintln(errOut, windowHint)
}
