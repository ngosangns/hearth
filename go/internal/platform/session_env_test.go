package platform

import (
	"reflect"
	"testing"
)

func TestDetachedEnvironDropsTheCallersSessionMarkers(t *testing.T) {
	in := []string{
		"PATH=/usr/bin",
		"ORCA_PROVIDER_TREE=f0e3",
		"ORCA_TERMINAL_HANDLE=structworker_1",
		"KIRO_SESSION_ID=abc",
		"TMUX=/tmp/tmux-501/default,1,0",
		"__CFBundleIdentifier=com.stablyai.orca",
		"HOME=/Users/me",
		"KIRO_HOME=/Users/me/.kiro",
	}
	got := DetachedEnviron(in)
	want := []string{"PATH=/usr/bin", "HOME=/Users/me", "KIRO_HOME=/Users/me/.kiro"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
