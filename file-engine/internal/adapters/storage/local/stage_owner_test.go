package local

import (
	"errors"
	"os"
	"strings"
	"testing"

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
