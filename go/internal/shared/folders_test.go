package shared

import "testing"

// An entry is one folder below installs/ and data/. A name of "." would make
// removing that one service remove them all, without ever leaving the root.
func TestAnEntryNamingMoreThanItsOwnFolderIsRefused(t *testing.T) {
	root := t.TempDir()
	good := SharedInstance{Name: "redis", Version: "8"}
	if err := good.CheckFolders(root, "redis@8"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []SharedInstance{
		{Name: ".", Version: "."},
		{Name: "redis", Version: "."},
		{Name: "redis", Version: ""},
		{Name: "redis/8", Version: "x"},
		{Name: "..", Version: "8"},
	} {
		if err := bad.CheckFolders(root, bad.ID()); err == nil {
			t.Errorf("accepted name %q version %q", bad.Name, bad.Version)
		}
	}
	if err := good.CheckFolders(root, "other@1"); err == nil {
		t.Error("accepted an entry saved under another id")
	}
}
