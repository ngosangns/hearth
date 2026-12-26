package updater

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAnUpdateRemovesTheStagesOfKilledOnes(t *testing.T) {
	home := t.TempDir()
	bundle := windowPath(home)
	writeWindow(t, bundle, windowBundleID, "2.0.0")
	stage := func(name string, age time.Duration) string {
		dir := filepath.Join(filepath.Dir(bundle), "."+windowName+"-update-"+name)
		if err := os.MkdirAll(filepath.Join(dir, "old.app"), 0o755); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	old, running := stage("1", 48*time.Hour), stage("2", time.Minute)
	latest := "2.0.0"
	var out bytes.Buffer
	code := finishWindow(context.Background(), updateEnv{home: home}, updateFlags{}, windowFake{},
		windowDocument(strings.Repeat("0", 64)), report{latest: &latest}, "done", &out, &out)
	if code != 0 {
		t.Fatal(out.String())
	}
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatal("the stage of a killed update stays")
	}
	if _, err := os.Lstat(running); err != nil {
		t.Fatal("the stage of a running update is gone")
	}
}
