package client

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ngosangns/hearth/go/internal/fileio"
	"github.com/ngosangns/hearth/go/internal/manager"
	"github.com/ngosangns/hearth/go/internal/paths"
	"github.com/ngosangns/hearth/go/internal/state"
)

// A daemon publishes its port before it finishes the lock's ownership proof. A
// client polling in between must wait, not report that the daemon exited.
func TestRegressionEnsureWaitsWhileTheDaemonPublishes(t *testing.T) {
	root := t.TempDir()
	io := fileio.New(true)
	runtimeDirectory := paths.ResolveRuntimeDirectory(root, "")
	metadata := state.ManagerMetadata{
		Version: 1, ProtocolVersion: state.ProtocolVersion, InstanceID: "test",
		Pid: int64(os.Getpid()), StartedAt: "2026-01-01T00:00:00Z",
	}
	if err := os.MkdirAll(filepath.Dir(runtimeDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	const token = "0123456789012345678901234567890123456789"
	lock, err := manager.ClaimLock(io, runtimeDirectory, &metadata, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) }))
	defer server.Close()
	_, portText, _ := net.SplitHostPort(server.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)

	done := make(chan error, 1)
	go func() {
		_, err := Ensure(context.Background(), root, nil)
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	published := metadata
	published.Port = uint16(port)
	raw, _ := json.Marshal(published)
	if err := io.WriteFile(lock.MetadataPath, string(raw)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("Ensure gave up between the port and the proof: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	key := manager.ReadLockOwnershipKey(io, runtimeDirectory)
	proof := manager.CreateLockOwnershipProof(*key, &published, token)
	raw, _ = json.Marshal(proof)
	if err := io.WriteFile(lock.ProofPath, string(raw)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Ensure did not see the published daemon")
	}
}
