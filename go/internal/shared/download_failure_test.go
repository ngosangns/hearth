package shared

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A failed or broken download must never count as installed, and the next
// attempt must be able to succeed.
func TestInstallSurvivesBadDownloads(t *testing.T) {
	payload := t.TempDir()
	if err := os.WriteFile(filepath.Join(payload, "bin"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "a.tar.gz")
	if out, err := exec.Command("tar", "-czf", archive, "-C", payload, ".").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v %s", err, out)
	}
	good, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	digest := func(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
	var serve func(http.ResponseWriter)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { serve(w) }))
	defer server.Close()

	root := t.TempDir()
	installDir := filepath.Join(root, "installs", "svc", "1")
	installer := &TarballInstaller{DownloadsDir: filepath.Join(root, "downloads")}
	install := func(sum string) error {
		_, err := installer.Install("svc@1", installDir, ArtifactSpec{URL: server.URL, Sha256: sum}, nil)
		return err
	}
	junk := []byte("<html>rate limited</html>")
	for name, c := range map[string]struct {
		serve func(http.ResponseWriter)
		sum   string
	}{
		"server error": {func(w http.ResponseWriter) { w.WriteHeader(500); _, _ = w.Write(good) }, digest(good)},
		"cut off": {func(w http.ResponseWriter) {
			w.Header().Set("content-length", "100000")
			_, _ = w.Write(good)
		}, digest(good)},
		"not an archive": {func(w http.ResponseWriter) { _, _ = w.Write(junk) }, digest(junk)},
		"no checksum":    {func(w http.ResponseWriter) { _, _ = w.Write(good) }, ""},
	} {
		serve = c.serve
		if err := install(c.sum); err == nil {
			t.Errorf("%s: installed", name)
		}
		if _, err := os.Stat(installDir); !os.IsNotExist(err) {
			t.Errorf("%s: left an install dir behind (%v)", name, err)
		}
	}
	serve = func(w http.ResponseWriter) { _, _ = w.Write(good) }
	if err := install(digest(good)); err != nil {
		t.Fatalf("after the failures: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installDir, installedMarker)); err != nil {
		t.Fatal(err)
	}
}
