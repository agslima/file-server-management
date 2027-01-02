package local

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Mutated lock guards can leak a descriptor. Stop after the first observed
// assertion failure during selected mutation execution only.
func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv("FSM_LOCAL_STORAGE_MUTATION") == "1" {
		if err := flag.Set("test.failfast", "true"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

func m7Write(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func m7AssertBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("protected bytes changed: %q, %v; want %q", got, err, want)
	}
}

func TestM7ObjectPathBoundaries(t *testing.T) {
	for _, raw := range []string{"../outside", "tenant/../../outside", ".fsm-private/file", ".FSM-PRIVATE/file", "tenant/../.fsm-private/file"} {
		if got, err := objectPath(raw); !errors.Is(err, os.ErrPermission) || got != "" {
			t.Errorf("unsafe object path accepted: %q => %q, %v", raw, got, err)
		}
	}
	for _, pair := range [][2]string{
		{"/tenants/acme/a", "tenants/acme/a"},
		{" tenants\\acme\\a ", "tenants/acme/a"},
		{"tenants/acme/.fsm-private", "tenants/acme/.fsm-private"},
		{"tenants/acme/.tmp-ordinary", "tenants/acme/.tmp-ordinary"},
		{"/", "."},
	} {
		if got, err := objectPath(pair[0]); err != nil || got != pair[1] {
			t.Errorf("valid logical path changed: %q => %q, %v", pair[0], got, err)
		}
	}
}

func TestM7SymlinkParents(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	st := New(root)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	sentinel := filepath.Join(outside, "sentinel")
	m7Write(t, sentinel, "outside")
	m7Write(t, filepath.Join(root, "source"), "inside")
	if err := os.Symlink(outside, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if f, err := st.Open(ctx, "alias/sentinel"); err == nil {
		_ = f.Close()
		t.Error("symlink parent read accepted")
	}
	if items, err := st.List(ctx, "alias"); err == nil || len(items) != 0 {
		t.Error("symlink parent listing accepted")
	}
	if exists, err := st.Exists(ctx, "alias/sentinel"); err == nil || exists {
		t.Error("symlink parent existence disclosed")
	}
	if err := st.AtomicWrite(ctx, "alias/sentinel", strings.NewReader("replace")); err == nil {
		t.Error("symlink parent write accepted")
	}
	if err := st.CreateFolder(ctx, "alias/new"); err == nil {
		t.Error("symlink parent create accepted")
	}
	if err := st.Move(ctx, "source", "alias/sentinel"); err == nil {
		t.Fatal("symlink destination accepted")
	}
	if err := st.Move(ctx, "alias/sentinel", "leak"); err == nil {
		t.Fatal("symlink source accepted")
	}
	if err := st.Delete(ctx, "alias/sentinel"); err == nil {
		t.Fatal("symlink parent delete accepted")
	}
	m7AssertBytes(t, sentinel, "outside")
	m7AssertBytes(t, filepath.Join(root, "source"), "inside")
	for _, path := range []string{filepath.Join(outside, "new"), filepath.Join(root, "leak")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected side effect: %s: %v", path, err)
		}
	}
	if err := st.Move(ctx, "source", "renamed"); err != nil {
		t.Fatal(err)
	}
	m7AssertBytes(t, filepath.Join(root, "renamed"), "inside")
	if err := st.Delete(ctx, "renamed"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "renamed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("valid delete did not remove target: %v", err)
	}
}

func TestM7FinalSymlink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	st := New(root)
	ctx := t.Context()
	sentinel := filepath.Join(outside, "sentinel")
	m7Write(t, sentinel, "outside")
	link := filepath.Join(root, "link")
	if err := os.Symlink(sentinel, link); err != nil {
		t.Fatal(err)
	}
	if f, err := st.Open(ctx, "link"); err == nil {
		_ = f.Close()
		t.Error("final symlink read accepted")
	}
	if exists, err := st.Exists(ctx, "link"); err != nil || exists {
		t.Errorf("final symlink existence disclosed: %v, %v", exists, err)
	}
	if items, err := st.List(ctx, "/"); err != nil || len(items) != 0 {
		t.Fatalf("final symlink listed: %+v, %v", items, err)
	}
	// Publication replaces the link itself, never its target.
	if err := st.AtomicWrite(ctx, "link", strings.NewReader("inside")); err != nil {
		t.Fatal(err)
	}
	m7AssertBytes(t, link, "inside")
	m7AssertBytes(t, sentinel, "outside")
	if err := st.Delete(ctx, "link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sentinel, link); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "link"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("final symlink not unlinked: %v", err)
	}
	m7AssertBytes(t, sentinel, "outside")
}

func TestM7DestinationSubstitution(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	st := New(root)
	ctx := t.Context()
	if err := st.AtomicWrite(ctx, "parent/report", strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "report")
	m7Write(t, sentinel, "outside")
	// Runs during the copy, before rename, without scheduler timing.
	err := st.AtomicWrite(ctx, "parent/report", partialWrite{after: func(_ *os.File) error {
		if err := os.Rename(filepath.Join(root, "parent"), filepath.Join(root, "detached")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "parent")); err != nil {
			t.Fatal(err)
		}
		return nil
	}})
	if err == nil {
		t.Error("publication followed substituted destination")
	}
	m7AssertBytes(t, filepath.Join(root, "detached", "report"), "original")
	m7AssertBytes(t, sentinel, "outside")
	checkNoScratch(t, root)
}

func TestM7CopyError(t *testing.T) {
	root := t.TempDir()
	st := New(root)
	ctx := t.Context()
	if err := st.AtomicWrite(ctx, "report", strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	err := st.AtomicWrite(ctx, "report", partialWrite{after: func(_ *os.File) error {
		return io.ErrUnexpectedEOF
	}})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("copy failure not preserved: %v", err)
	}
	m7AssertBytes(t, filepath.Join(root, "report"), "original")
	checkNoScratch(t, root)
	if err := st.AtomicWrite(ctx, "report", strings.NewReader("complete")); err != nil {
		t.Fatal(err)
	}
	m7AssertBytes(t, filepath.Join(root, "report"), "complete")
}

func TestM7CreateFolderPreservesResolutionError(t *testing.T) {
	root := t.TempDir()
	m7Write(t, filepath.Join(root, "file"), "original")
	if err := New(root).CreateFolder(t.Context(), "file/child"); !errors.Is(err, unix.ENOTDIR) {
		t.Fatalf("folder resolution error not preserved: %v", err)
	}
	m7AssertBytes(t, filepath.Join(root, "file"), "original")
}

func TestM7NamespaceLockOutcomes(t *testing.T) {
	for _, op := range []string{"move", "delete"} {
		t.Run(op, func(t *testing.T) {
			root := t.TempDir()
			st := New(root)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			source := filepath.Join(root, "source")
			m7Write(t, source, "original")
			canceled, stop := context.WithCancel(ctx)
			stop()
			run := func(c context.Context) error {
				if op == "move" {
					return st.Move(c, "source", "destination")
				}
				return st.Delete(c, "source")
			}
			if err := run(canceled); !errors.Is(err, context.Canceled) {
				t.Fatalf("namespace lock error not preserved: %v", err)
			}
			m7AssertBytes(t, source, "original")
			if err := run(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(source); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("successful operation did not remove source: %v", err)
			}
			if op == "move" {
				m7AssertBytes(t, filepath.Join(root, "destination"), "original")
			}
		})
	}
}
