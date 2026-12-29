package local

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/storage"

	"golang.org/x/sys/unix"
)

func TestClaimStagePreservesSyscallErrors(t *testing.T) {
	root := t.TempDir()
	store := New(root)
	const stage = "/quarantine/acme/report"
	if err := store.AtomicWrite(t.Context(), stage, strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	_, _, err := store.ClaimStage(t.Context(), stage)
	if !errors.Is(err, unix.ENODATA) || !strings.Contains(err.Error(), "stage owner attribute size") {
		t.Fatalf("expected missing owner attribute, got %v", err)
	}

	f, err := os.Open(root + stage)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReadHandle(f)
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	_, _, err = store.ClaimStage(t.Context(), stage)
	if !errors.Is(err, unix.EWOULDBLOCK) || !strings.Contains(err.Error(), "lock stage owner") {
		t.Fatalf("expected lock contention, got %v", err)
	}
}

func ownedStageFixture(t *testing.T) (*LocalStorage, storage.StageLease, storage.PublicationIdentity) {
	t.Helper()
	st := New(t.TempDir())
	id := storage.PublicationIdentity{Stage: "/quarantine/acme/owned-report", Destination: privateTarget, Operation: "owned", Size: 7, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("payload")))}
	lease, err := st.WriteOwnedStage(t.Context(), id.Stage, strings.NewReader("payload"), id.Operation, func() ([]byte, error) {
		return []byte("pending"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lease.Close() })
	return st, lease, id
}

func TestOwnedStageLeasePersistence(t *testing.T) {
	st, lease, id := ownedStageFixture(t)
	if _, _, err := st.ClaimStage(t.Context(), id.Stage); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("live lease was not exclusive: %v", err)
	}
	if err := lease.WithUnpublishedStage(t.Context(), id, func() error { return lease.SaveOwner([]byte("resolved")) }); err != nil {
		t.Fatal(err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, raw, err := st.ClaimStage(t.Context(), id.Stage)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReadHandle(reopened)
	if string(raw) != "resolved" {
		t.Fatalf("owner decision lost: %q", raw)
	}
}

func TestOwnedStageCleanupGuards(t *testing.T) {
	st, lease, id := ownedStageFixture(t)
	calls := 0
	record := func() error { calls++; return nil }
	if err := lease.DiscardExpired(t.Context(), id, time.Time{}, record); !errors.Is(err, errGeneration) || calls != 0 {
		t.Fatalf("young stage accepted: %v, callbacks %d", err, calls)
	}
	rejected := errors.New("decision sync failed")
	if err := lease.DiscardExpired(t.Context(), id, time.Now().Add(time.Hour), func() error { return rejected }); !errors.Is(err, rejected) {
		t.Fatalf("callback error lost: %v", err)
	}
	if exists, err := st.Exists(t.Context(), id.Stage); err != nil || !exists {
		t.Fatalf("failed decision removed stage: %v", err)
	}
	if err := lease.DiscardExpired(t.Context(), id, time.Now().Add(time.Hour), record); err != nil || calls != 1 {
		t.Fatalf("retirement failed: %v, callbacks %d", err, calls)
	}
	if exists, err := st.Exists(t.Context(), id.Stage); err != nil || exists {
		t.Fatalf("stage remains after retirement: %v", err)
	}
}

func TestOwnedStageRejectsReplacement(t *testing.T) {
	st, lease, id := ownedStageFixture(t)
	if err := st.AtomicWrite(t.Context(), id.Stage, strings.NewReader("successor")); err != nil {
		t.Fatal(err)
	}
	called := false
	err := lease.WithUnpublishedStage(t.Context(), id, func() error { called = true; return nil })
	if !errors.Is(err, errGeneration) || called {
		t.Fatalf("stale lease authorized decision: %v", err)
	}
}

func TestOwnedStageInvalidRequests(t *testing.T) {
	st := New(t.TempDir())
	for _, name := range []string{"/tenants/acme/report", "/../outside"} {
		if _, err := st.WriteOwnedStage(t.Context(), name, strings.NewReader(""), "op", nil); !errors.Is(err, errGeneration) {
			t.Fatalf("invalid write path %q: %v", name, err)
		}
		if _, _, err := st.ClaimStage(t.Context(), name); !errors.Is(err, errGeneration) {
			t.Fatalf("invalid claim path %q: %v", name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := st.ClaimStage(ctx, "/quarantine/acme/missing"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	rejected := errors.New("owner unavailable")
	name := "/quarantine/acme/failed"
	_, err := st.WriteOwnedStage(t.Context(), name, strings.NewReader("payload"), "op", func() ([]byte, error) { return nil, rejected })
	if !errors.Is(err, rejected) {
		t.Fatalf("owner error lost: %v", err)
	}
	if exists, err := st.Exists(t.Context(), name); err != nil || exists {
		t.Fatalf("failed owner published stage: %v", err)
	}
}
