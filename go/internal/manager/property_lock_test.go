package manager

import (
	"testing"

	"github.com/ngosangns/hearth/go/internal/state"
)

// TestPropertyLockProof: a lock is only treated as hearth's own when nothing in
// it has been changed. Every single change to what was signed, to the proof or
// to the key fails.
func TestPropertyLockProof(t *testing.T) {
	meta := state.ManagerMetadata{Version: 1, ProtocolVersion: 3, InstanceID: "i-1", Pid: 4242, Port: 5000, StartedAt: "2026-01-02T03:04:05.000Z"}
	key, token := "key", "token"
	proof := CreateLockOwnershipProof(key, &meta, token)
	if !VerifyLockOwnershipProof(&key, &meta, token, &proof) {
		t.Fatal("an untouched proof was refused")
	}
	metadata := []func(*state.ManagerMetadata){
		func(m *state.ManagerMetadata) { m.Version++ },
		func(m *state.ManagerMetadata) { m.ProtocolVersion++ },
		func(m *state.ManagerMetadata) { m.InstanceID += "x" },
		func(m *state.ManagerMetadata) { m.Pid++ },
		func(m *state.ManagerMetadata) { m.Port++ },
		func(m *state.ManagerMetadata) { m.StartedAt += " " },
	}
	for i, change := range metadata {
		changed, forged := meta, proof
		change(&changed)
		if VerifyLockOwnershipProof(&key, &changed, token, &proof) {
			t.Errorf("metadata change %d passed against the old proof", i)
		}
		// The proof rewritten to match still carries the old signature.
		forged.Metadata = changed
		if VerifyLockOwnershipProof(&key, &changed, token, &forged) {
			t.Errorf("metadata change %d passed with a rewritten proof", i)
		}
	}
	other := "other"
	if VerifyLockOwnershipProof(nil, &meta, token, &proof) || VerifyLockOwnershipProof(&other, &meta, token, &proof) {
		t.Error("passed without the key")
	}
	if VerifyLockOwnershipProof(&key, &meta, token+"x", &proof) {
		t.Error("passed with another token")
	}
	for _, field := range []func(*state.LockOwnershipProof){
		func(p *state.LockOwnershipProof) { p.Version++ },
		func(p *state.LockOwnershipProof) { p.TokenDigest = sha256Hex([]byte("x")) },
		func(p *state.LockOwnershipProof) { p.Signature = sha256Hex([]byte("x")) },
		func(p *state.LockOwnershipProof) { p.Signature = "" },
	} {
		changed := proof
		field(&changed)
		if VerifyLockOwnershipProof(&key, &meta, token, &changed) {
			t.Errorf("passed with proof %+v", changed)
		}
	}
}
