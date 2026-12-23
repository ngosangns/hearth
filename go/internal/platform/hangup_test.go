//go:build darwin || linux

package platform

import (
	"os"
	"testing"
)

func TestReaderGone(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if ReaderGone(w.Fd()) {
		t.Fatal("an open pipe reads as closed")
	}
	r.Close()
	if !ReaderGone(w.Fd()) {
		t.Fatal("a closed pipe reads as open")
	}
}
