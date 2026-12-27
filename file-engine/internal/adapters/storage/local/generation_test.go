package local

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func seededPublication(t *testing.T, root string) storage.PublicationIdentity {
	t.Helper()
	id := storage.PublicationIdentity{Operation: "upl_original", Destination: privateTarget, Stage: "/quarantine/acme/upl_original-report", Size: 7, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte("payload")))}
	for name, tag := range map[string]string{id.Stage: "stage:", id.Destination: "head:"} {
		if err := New(root).WriteGeneration(t.Context(), name, strings.NewReader("payload"), tag+id.Operation); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func TestRetirementRejectsPublishedLink(t *testing.T) {
	root := t.TempDir()
	id := seededPublication(t, root)
	st := New(root)
	alias := filepath.Join(root, "tenants", "acme", "alias")
	if err := os.Link(filepath.Join(root, id.Stage), alias); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireGeneration(t.Context(), id); !errors.Is(err, errGeneration) {
		t.Fatalf("linked stage: %v", err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireGeneration(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func TestPausedRetirementRechecksAfterWriterCommit(t *testing.T) {
	root := t.TempDir()
	id := seededPublication(t, root)
	st := New(root)
	// Pause a receipt owner before it enters the storage mutation boundary.
	// Another adapter commits an identical replacement during that pause.
	err := st.WithReceipts(t.Context(), func(_ storage.Receipts) error {
		if err := New(root).AtomicWrite(t.Context(), id.Destination, strings.NewReader("payload")); err != nil {
			return err
		}
		return st.RetireGeneration(t.Context(), id)
	})
	if !errors.Is(err, errGeneration) {
		t.Fatalf("replacement: %v", err)
	}
	if exists, err := st.Exists(t.Context(), id.Stage); err != nil || !exists {
		t.Fatalf("stage lost: %v", err)
	}
}

func TestRetirementUsesCrossInstanceMutationLock(t *testing.T) {
	root := t.TempDir()
	lock, err := New(root).lockNamespace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeReadHandle(lock)
	other, err := New(root).scratch()
	if err != nil {
		t.Fatal(err)
	}
	defer closeReadHandle(other)
	if err := unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatalf("mutation was not fenced: %v", err)
	}
}
