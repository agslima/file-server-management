package local

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// io.Copy calls WriteTo with the actual scratch file. Observe it after a
// partial write without relying on scheduler timing or guessing its name.
type partialWrite struct {
	io.Reader
	after func(*os.File) error
}

func (p partialWrite) WriteTo(w io.Writer) (int64, error) {
	f := w.(*os.File)
	n, err := f.WriteString("partial")
	if err == nil {
		err = p.after(f)
	}
	return int64(n), err
}

const privateTarget = "/tenants/acme/docs/report"

func TestLocalScratchIsolation(t *testing.T) {
	root := t.TempDir()
	st := New(root)
	ctx := t.Context()
	if err := st.AtomicWrite(ctx, privateTarget, strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(root, scratchDir)
	link := filepath.Join(root, "tenants", "acme", "docs", "alias")
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	err := st.AtomicWrite(ctx, privateTarget, partialWrite{after: func(f *os.File) error {
		name := filepath.Base(f.Name())
		if filepath.Dir(f.Name()) != private {
			t.Fatalf("scratch outside private directory: %s", f.Name())
		}
		for _, dir := range []string{"/" + scratchDir, "/tenants/acme/docs/alias", "/tenants/../" + scratchDir} {
			checkPrivatePath(t, st, dir, name)
		}
		for _, dir := range []string{"/", "/tenants/acme/docs"} {
			items, err := st.List(ctx, dir)
			if err != nil || len(items) != 1 {
				t.Fatalf("list %q: %+v, %v", dir, items, err)
			}
		}
		checkTarget(t, root, "original")
		_, err := f.WriteString("-complete")
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	checkTarget(t, root, "partial-complete")
	checkNoScratch(t, root)
}

func checkPrivatePath(t *testing.T, st *LocalStorage, dir, name string) {
	t.Helper()
	ctx := t.Context()
	path := dir + "/" + name
	if _, err := st.List(ctx, dir); err == nil {
		t.Errorf("listed %s", dir)
	}
	if f, err := st.Open(ctx, path); err == nil {
		_ = f.Close()
		t.Errorf("opened %s", path)
	}
	if exists, _ := st.Exists(ctx, path); exists {
		t.Errorf("found %s", path)
	}
	if err := st.CreateFolder(ctx, path+"-dir"); err == nil {
		t.Errorf("created folder under %s", dir)
	}
	if err := st.AtomicWrite(ctx, path, strings.NewReader("replace")); err == nil {
		t.Errorf("overwrote %s", path)
	}
	if err := st.Move(ctx, path, "/tenants/acme/docs/leak"); err == nil {
		t.Errorf("moved %s", path)
	}
	if err := st.Move(ctx, privateTarget, path); err == nil {
		t.Errorf("replaced %s", path)
	}
	if err := st.Delete(ctx, path); err == nil {
		t.Errorf("deleted %s", path)
	}
}

func checkTarget(t *testing.T, root, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, privateTarget))
	if err != nil || string(b) != want {
		t.Fatalf("destination %q, %v, want %q", b, err, want)
	}
}

func checkNoScratch(t *testing.T, root string) {
	t.Helper()
	items, err := os.ReadDir(filepath.Join(root, scratchDir))
	if err != nil || len(items) != 0 {
		t.Fatalf("residual scratch: %v, %v", items, err)
	}
}

func TestLocalPublicationFailures(t *testing.T) {
	root := t.TempDir()
	st := New(root)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := st.AtomicWrite(ctx, privateTarget, strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		after func(*os.File) error
		want  error
	}{
		{"read", func(*os.File) error { return io.ErrUnexpectedEOF }, io.ErrUnexpectedEOF},
		{"close", func(f *os.File) error { return f.Close() }, os.ErrClosed},
		{"cancel", func(*os.File) error { cancel(); return nil }, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := st.AtomicWrite(ctx, privateTarget, partialWrite{after: tc.after})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			checkTarget(t, root, "original")
			checkNoScratch(t, root)
		})
	}
	if err := st.AtomicWrite(t.Context(), "/tenants/acme/docs", strings.NewReader("replace directory")); err == nil {
		t.Fatal("expected rename failure")
	}
	checkTarget(t, root, "original")
	checkNoScratch(t, root)
}

func TestLocalUnsafeScratch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(string) error
	}{
		{"symlink", func(path string) error { return os.Symlink(t.TempDir(), path) }},
		{"permissive", func(path string) error {
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
			return os.Chmod(path, 0o750)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := tc.setup(filepath.Join(root, scratchDir)); err != nil {
				t.Fatal(err)
			}
			if err := New(root).AtomicWrite(t.Context(), privateTarget, strings.NewReader("private")); err == nil {
				t.Fatal("accepted unsafe scratch")
			}
		})
	}
}

func TestFailedMoveDoesNotTruncateDestination(t *testing.T) {
	root := t.TempDir()
	st := New(root)
	ctx := t.Context()
	if err := st.AtomicWrite(ctx, privateTarget, strings.NewReader("original")); err != nil {
		t.Fatal(err)
	}
	const folder = "/tenants/acme/docs/folder"
	if err := st.CreateFolder(ctx, folder); err != nil {
		t.Fatal(err)
	}
	if err := st.Move(ctx, folder, privateTarget); err == nil {
		t.Fatal("moved directory over file")
	}
	checkTarget(t, root, "original")
}

func TestLocalConcurrentPublication(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 2)
	resume := make(chan struct{})
	done := make(chan error, 2)
	for _, suffix := range []string{"one", "two"} {
		reader := partialWrite{after: func(f *os.File) error {
			started <- f.Name()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-resume:
				_, err := f.WriteString(suffix)
				return err
			}
		}}
		go func() { done <- New(root).AtomicWrite(ctx, privateTarget, reader) }()
	}
	names := map[string]bool{}
	for range 2 {
		select {
		case name := <-started:
			names[name] = true
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(names) != 2 {
		t.Error("writers shared scratch file")
	}
	if _, err := os.Stat(filepath.Join(root, privateTarget)); !os.IsNotExist(err) {
		t.Errorf("premature publication: %v", err)
	}
	close(resume)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, privateTarget))
	if err != nil || (string(data) != "partialone" && string(data) != "partialtwo") {
		t.Fatalf("torn write: %q, %v", data, err)
	}
	checkNoScratch(t, root)
}

func TestLocalInterruptedPublication(t *testing.T) {
	const childRoot = "FSM_TEST_INTERRUPTED_WRITE_ROOT"
	if root := os.Getenv(childRoot); root != "" {
		err := New(root).AtomicWrite(t.Context(), privateTarget, partialWrite{after: func(*os.File) error { os.Exit(23); return nil }})
		t.Fatalf("did not interrupt write: %v", err)
	}
	root := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLocalInterruptedPublication$")
	cmd.Env = append(os.Environ(), childRoot+"="+root)
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("child exit: %v", err)
	}
	files, err := os.ReadDir(filepath.Join(root, scratchDir))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one private orphan: %v, %v", files, err)
	}
	st := New(root)
	checkPrivatePath(t, st, "/"+scratchDir, files[0].Name())
	if found, err := st.Exists(t.Context(), privateTarget); err != nil || found {
		t.Fatalf("unexpected publication: %v, %v", found, err)
	}
}
