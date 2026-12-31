package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func TestGenerationPathsRejectUnrelatedIdentities(t *testing.T) {
	valid := storage.PublicationIdentity{Stage: "/quarantine/acme/op-file", Destination: "/tenants/acme/docs/file", Operation: "op"}
	stage, head, err := generationPaths(valid)
	if err != nil || stage != "quarantine/acme/op-file" || head != "tenants/acme/docs/file" {
		t.Fatalf("paths=%q %q, error=%v", stage, head, err)
	}
	for _, tc := range []struct {
		name  string
		alter func(*storage.PublicationIdentity)
	}{
		{"traversing stage", func(id *storage.PublicationIdentity) { id.Stage = "../../outside" }},
		{"nonquarantine stage", func(id *storage.PublicationIdentity) { id.Stage = "/tenants/acme/op-file" }},
		{"missing operation", func(id *storage.PublicationIdentity) { id.Operation = "" }},
		{"traversing destination", func(id *storage.PublicationIdentity) { id.Destination = "../../outside" }},
		{"nontenant destination", func(id *storage.PublicationIdentity) { id.Destination = "/quarantine/acme/file" }},
		{"missing stage tenant", func(id *storage.PublicationIdentity) { id.Stage = "/quarantine/op-file" }},
		{"nested stage", func(id *storage.PublicationIdentity) { id.Stage = "/quarantine/acme/op-dir/file" }},
		{"wrong operation", func(id *storage.PublicationIdentity) { id.Operation = "other" }},
		{"other tenant", func(id *storage.PublicationIdentity) { id.Destination = "/tenants/beta/docs/file" }},
		{"tenant prefix collision", func(id *storage.PublicationIdentity) { id.Destination = "/tenants/acme2/docs/file" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := valid
			tc.alter(&id)
			stage, head, err := generationPaths(id)
			if !errors.Is(err, errGeneration) || stage != "" || head != "" {
				t.Fatalf("invalid identity accepted: paths=%q %q, error=%v", stage, head, err)
			}
		})
	}
}

func TestStampGenerationCannotReplaceExistingStamp(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "generation")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	if err := stampGeneration(f, "stage:first"); err != nil {
		t.Fatal(err)
	}
	if err := stampGeneration(f, "stage:replacement"); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("replacing generation stamp: %v", err)
	}
	var tag [64]byte
	n, err := unix.Fgetxattr(int(f.Fd()), generationAttr, tag[:])
	if err != nil {
		t.Fatal(err)
	}
	if string(tag[:n]) != "stage:first" {
		t.Fatalf("stamp changed: tag=%q", tag[:n])
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stampGeneration(f, "stage:closed"); !errors.Is(err, unix.EBADF) {
		t.Fatalf("closed descriptor accepted: %v", err)
	}
}

func TestCheckGenerationRejectsUnverifiedObjects(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string, *storage.PublicationIdentity) error
		want   error
	}{
		{name: "valid"},
		{name: "wrong size", mutate: func(_ string, id *storage.PublicationIdentity) error { id.Size++; return nil }, want: errGeneration},
		{name: "same-size content change", mutate: func(name string, _ *storage.PublicationIdentity) error {
			return os.WriteFile(name, []byte("PAYLOAD"), 0o600)
		}, want: errGeneration},
		{name: "wrong digest", mutate: func(_ string, id *storage.PublicationIdentity) error { id.Digest = strings.Repeat("0", 64); return nil }, want: errGeneration},
		{name: "missing stamp", mutate: func(name string, _ *storage.PublicationIdentity) error { return unix.Removexattr(name, generationAttr) }, want: errGeneration},
		{name: "wrong stamp", mutate: func(name string, _ *storage.PublicationIdentity) error {
			return unix.Setxattr(name, generationAttr, []byte("stage:unrelated"), unix.XATTR_REPLACE)
		}, want: errGeneration},
		{name: "oversized stamp", mutate: func(name string, _ *storage.PublicationIdentity) error {
			return unix.Setxattr(name, generationAttr, []byte(strings.Repeat("x", 256)), unix.XATTR_REPLACE)
		}, want: errGeneration},
		{name: "hard link", mutate: func(name string, _ *storage.PublicationIdentity) error { return os.Link(name, name+"-alias") }, want: errGeneration},
		{name: "missing file", mutate: func(name string, _ *storage.PublicationIdentity) error { return os.Remove(name) }, want: os.ErrNotExist},
		{name: "directory", mutate: func(name string, _ *storage.PublicationIdentity) error {
			if err := os.Remove(name); err != nil {
				return err
			}
			return os.Mkdir(name, 0o700)
		}, want: errGeneration},
		{name: "symlink", mutate: func(name string, _ *storage.PublicationIdentity) error {
			if err := os.Remove(name); err != nil {
				return err
			}
			return os.Symlink("../../tenants/acme/docs/report", name)
		}, want: unix.ELOOP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			id := seededPublication(t, root)
			if tc.mutate != nil {
				if err := tc.mutate(filepath.Join(root, id.Stage), &id); err != nil {
					t.Fatal(err)
				}
			}
			dir, name, err := New(root).parent(id.Stage, false)
			if err != nil {
				t.Fatal(err)
			}
			defer closeReadHandle(dir)
			if err := checkGeneration(t.Context(), dir, name, "stage:"+id.Operation, id); !errors.Is(err, tc.want) {
				t.Fatalf("verification error=%v, want %v", err, tc.want)
			}
		})
	}
}

func assertGenerationPresent(t *testing.T, root, name string) {
	t.Helper()
	if content, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(content) != "payload" {
		t.Fatalf("generation %q was changed or removed: content=%q, error=%v", name, content, err)
	}
}

func TestGenerationCleanupFailurePreservesStage(t *testing.T) {
	for _, operation := range []struct {
		name string
		call func(*LocalStorage, context.Context, storage.PublicationIdentity) error
	}{
		{"retire", (*LocalStorage).RetireGeneration},
		{"discard", (*LocalStorage).DiscardUnpublished},
	} {
		t.Run(operation.name, func(t *testing.T) {
			root := t.TempDir()
			id := seededPublication(t, root)
			st := New(root)
			bad := id
			bad.Stage = "/quarantine/beta/other-stage"
			if err := operation.call(st, t.Context(), bad); !errors.Is(err, errGeneration) {
				t.Fatalf("invalid identity: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := operation.call(st, ctx, id); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled cleanup: %v", err)
			}
			if err := operation.call(New(""), t.Context(), id); !errors.Is(err, os.ErrInvalid) {
				t.Fatalf("invalid root: %v", err)
			}
			assertGenerationPresent(t, root, id.Stage)
			assertGenerationPresent(t, root, id.Destination)
		})
	}
}

func TestRetireGenerationRequiresVerifiedHeadAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	id := seededPublication(t, root)
	st := New(root)
	if err := st.RetireGeneration(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, id.Stage)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired stage remains: %v", err)
	}
	if err := st.RetireGeneration(t.Context(), id); err != nil {
		t.Fatalf("repeat retirement: %v", err)
	}
	assertGenerationPresent(t, root, id.Destination)
	for _, missingParent := range []bool{false, true} {
		root := t.TempDir()
		id := seededPublication(t, root)
		if err := os.Remove(filepath.Join(root, id.Destination)); err != nil {
			t.Fatal(err)
		}
		if missingParent {
			if err := os.Remove(filepath.Dir(filepath.Join(root, id.Destination))); err != nil {
				t.Fatal(err)
			}
		}
		if err := New(root).RetireGeneration(t.Context(), id); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing head authorized retirement: %v", err)
		}
		assertGenerationPresent(t, root, id.Stage)
	}
}

func TestDiscardUnpublishedDoesNotDeletePublishedOrUnrelatedHead(t *testing.T) {
	for _, head := range []string{"own", "other generation", "unstamped", "missing", "missing parent", "oversized stamp", "symlink"} {
		t.Run(head, func(t *testing.T) {
			root := t.TempDir()
			id := seededPublication(t, root)
			name := filepath.Join(root, id.Destination)
			var err error
			switch head {
			case "other generation":
				err = unix.Setxattr(name, generationAttr, []byte("head:other"), unix.XATTR_REPLACE)
			case "unstamped":
				err = unix.Removexattr(name, generationAttr)
			case "missing", "missing parent", "symlink":
				err = os.Remove(name)
				if err == nil && head == "missing parent" {
					err = os.Remove(filepath.Dir(name))
				}
				if err == nil && head == "symlink" {
					err = os.Symlink(filepath.Join(root, id.Stage), name)
				}
			case "oversized stamp":
				err = unix.Setxattr(name, generationAttr, []byte(strings.Repeat("x", 512)), unix.XATTR_REPLACE)
			}
			if err != nil {
				t.Fatal(err)
			}
			err = New(root).DiscardUnpublished(t.Context(), id)
			if head == "own" || head == "oversized stamp" || head == "symlink" {
				if err == nil {
					t.Fatal("unverifiable destination allowed stage deletion")
				}
				assertGenerationPresent(t, root, id.Stage)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(filepath.Join(root, id.Stage)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("stage was not discarded: %v", err)
				}
			}
			if head != "missing" && head != "missing parent" {
				assertGenerationPresent(t, root, id.Destination)
			}
		})
	}
}

func TestVerifiedStageCallbackFailuresDoNotUnlink(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		root := t.TempDir()
		id := seededPublication(t, root)
		ctx, cancel := context.WithCancel(t.Context())
		cause := errors.New("receipt persistence failed")
		if canceled {
			cause = context.Canceled
		}
		calls := 0
		err := New(root).unlinkVerifiedStage(ctx, id.Stage, id, func() error {
			calls++
			if canceled {
				cancel()
				return nil
			}
			return cause
		})
		cancel()
		if !errors.Is(err, cause) || calls != 1 {
			t.Fatalf("callback calls=%d, error=%v, want %v", calls, err, cause)
		}
		assertGenerationPresent(t, root, id.Stage)
	}
	t.Run("missing stage cannot persist a receipt", func(t *testing.T) {
		root := t.TempDir()
		id := seededPublication(t, root)
		if err := os.Remove(filepath.Join(root, id.Stage)); err != nil {
			t.Fatal(err)
		}
		called := false
		err := New(root).unlinkVerifiedStage(t.Context(), id.Stage, id, func() error { called = true; return nil })
		if !errors.Is(err, os.ErrNotExist) || called {
			t.Fatalf("callback called=%v, error=%v", called, err)
		}
	})
	t.Run("successful callback precedes unlink", func(t *testing.T) {
		root := t.TempDir()
		id := seededPublication(t, root)
		calls := 0
		err := New(root).unlinkVerifiedStage(t.Context(), id.Stage, id, func() error { calls++; assertGenerationPresent(t, root, id.Stage); return nil })
		if err != nil || calls != 1 {
			t.Fatalf("callback calls=%d, error=%v", calls, err)
		}
		if _, err := os.Lstat(filepath.Join(root, id.Stage)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stage remains: %v", err)
		}
	})
}

func TestPublicationEvidencePersistsOnlyUnderVerifiedNamespaceLock(t *testing.T) {
	for _, head := range []string{"published", "missing", "missing parent"} {
		root := t.TempDir()
		id := seededPublication(t, root)
		absent := head != "published"
		if absent {
			if err := os.Remove(filepath.Join(root, id.Destination)); err != nil {
				t.Fatal(err)
			}
			if head == "missing parent" {
				if err := os.Remove(filepath.Dir(filepath.Join(root, id.Destination))); err != nil {
					t.Fatal(err)
				}
			}
		}
		calls := 0
		cause := errors.New("persist failed")
		err := New(root).WithPublicationEvidence(t.Context(), id, absent, func() error {
			calls++
			other, err := New(root).scratch()
			if err != nil {
				return err
			}
			defer closeReadHandle(other)
			if err := unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
				t.Fatalf("namespace unlocked during persistence: %v", err)
			}
			return cause
		})
		if !errors.Is(err, cause) || calls != 1 {
			t.Fatalf("persist calls=%d, error=%v", calls, err)
		}
		assertGenerationPresent(t, root, id.Stage)
		lockCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		lock, err := New(root).lockNamespace(lockCtx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		closeReadHandle(lock)
	}
}

func TestPublicationEvidenceRejectsUnverifiedState(t *testing.T) {
	for _, scenario := range []string{"invalid identity", "canceled", "invalid root", "missing stage", "missing stage parent", "missing head", "unexpected head", "missing head parent", "long head name"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			id := seededPublication(t, root)
			st := New(root)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			absent := false
			var setupErr error
			var want error
			switch scenario {
			case "invalid identity":
				id.Operation = ""
				want = errGeneration
			case "canceled":
				cancel()
				want = context.Canceled
			case "invalid root":
				st = New("")
				want = os.ErrInvalid
			case "missing stage", "missing stage parent":
				setupErr = os.Remove(filepath.Join(root, id.Stage))
				want = os.ErrNotExist
				if setupErr == nil && scenario == "missing stage parent" {
					setupErr = os.Remove(filepath.Dir(filepath.Join(root, id.Stage)))
				}
			case "missing head", "missing head parent":
				setupErr = os.Remove(filepath.Join(root, id.Destination))
				want = os.ErrNotExist
				if setupErr == nil && scenario == "missing head parent" {
					setupErr = os.Remove(filepath.Dir(filepath.Join(root, id.Destination)))
				}
			case "unexpected head":
				absent = true
				want = errGeneration
			case "long head name":
				absent = true
				id.Destination = "/tenants/acme/docs/" + strings.Repeat("x", 256)
				want = unix.ENAMETOOLONG
			}
			if setupErr != nil {
				t.Fatal(setupErr)
			}
			called := false
			err := st.WithPublicationEvidence(ctx, id, absent, func() error { called = true; return nil })
			if !errors.Is(err, want) || called {
				t.Fatalf("persist called=%v, error=%v, want %v", called, err, want)
			}
		})
	}
}
