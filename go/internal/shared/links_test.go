package shared

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// A half-made install is moved aside before the next try. Behind a link that
// would move a folder that is not hearth's.
func TestInstallMovesNothingBehindALink(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "root")
	elsewhere := filepath.Join(outer, "elsewhere")
	keep := filepath.Join(elsewhere, "1", "keep.txt")
	staging := filepath.Join(root, "downloads", "x.extract")
	for _, dir := range []string{filepath.Dir(keep), staging, filepath.Join(root, "installs")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(keep, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, "installs", "x")); err != nil {
		t.Fatal(err)
	}
	if _, err := finishInstall(staging, filepath.Join(root, "downloads", "x.tar.gz"), filepath.Join(root, "installs", "x", "1"), root); err == nil {
		t.Error("the install went through")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a folder outside the root was moved: %v", err)
	}
}

// A port another program uses on a different address of this machine is free on
// 127.0.0.1 only. A service that listens on every address cannot start there.
func TestAllocatePortsSkipsAPortUsedOnAnotherAddress(t *testing.T) {
	base := DeriveBasePort("x@1")
	other, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2), Port: int(base)})
	if err != nil {
		t.Skipf("no second loopback address here: %v", err)
	}
	defer other.Close()
	if ports := AllocatePorts("x@1", 1, nil); len(ports) != 1 || ports[0] == base {
		t.Fatalf("got %v, want a port after %d", ports, base)
	}
}
