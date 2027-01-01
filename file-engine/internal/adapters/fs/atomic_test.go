package fsadapter

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func requireNoAtomicTemps(t *testing.T, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	if err != nil || len(files) != 0 {
		t.Fatalf("temporary files=%v, error=%v", files, err)
	}
}

func TestAtomicWriteFileCreatesAndReplaces(t *testing.T) {
	target := filepath.Join(t.TempDir(), "nested", "docs", "file")
	for _, content := range []string{"original", "replacement", ""} {
		if err := AtomicWriteFile(target, 0o640, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != content {
			t.Fatalf("content=%q, error=%v; want %q", got, err, content)
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Errorf("mode=%o, want 640", info.Mode().Perm())
		}
		requireNoAtomicTemps(t, filepath.Dir(target))
	}
}

func TestAtomicWriteFilePublishesOnlyAfterReading(t *testing.T) {
	target := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	source := strings.NewReader("replacement")
	reads := 0
	reader := readFunc(func(p []byte) (int, error) {
		reads++
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "original" {
			t.Errorf("content before commit=%q, error=%v", got, err)
		}
		return source.Read(p)
	})
	if err := AtomicWriteFile(target, 0o640, reader); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if reads == 0 || err != nil || string(got) != "replacement" {
		t.Fatalf("reads=%d, content=%q, error=%v", reads, got, err)
	}
	requireNoAtomicTemps(t, filepath.Dir(target))
}

func TestAtomicWriteFileReadFailurePreservesDestination(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new file", true: "existing file"}[existing], func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "file")
			if existing {
				if err := os.WriteFile(target, []byte("original"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			readErr := errors.New("source interrupted")
			reader := io.MultiReader(strings.NewReader("partial content"), iotest.ErrReader(readErr))
			if err := AtomicWriteFile(target, 0o640, reader); !errors.Is(err, readErr) {
				t.Fatalf("error=%v, want source error", err)
			}
			got, err := os.ReadFile(target)
			if existing {
				if err != nil || string(got) != "original" {
					t.Fatalf("original changed: content=%q, error=%v", got, err)
				}
				info, err := os.Stat(target)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0o600 {
					t.Errorf("original permissions changed: %o", info.Mode().Perm())
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed write published content=%q, error=%v", got, err)
			}
			requireNoAtomicTemps(t, filepath.Dir(target))
		})
	}
}

func TestAtomicWriteFileFilesystemFailures(t *testing.T) {
	t.Run("parent is a file", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "parent")
		if err := os.WriteFile(parent, []byte("parent content"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AtomicWriteFile(filepath.Join(parent, "file"), 0o600, strings.NewReader("data")); err == nil {
			t.Fatal("write succeeded through a file parent")
		}
		got, err := os.ReadFile(parent)
		if err != nil || string(got) != "parent content" {
			t.Fatalf("parent changed: content=%q, error=%v", got, err)
		}
	})
	t.Run("temporary file creation denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory write permissions")
		}
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Error(err)
			}
		})
		if err := AtomicWriteFile(filepath.Join(dir, "file"), 0o600, strings.NewReader("data")); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("error=%v, want permission denied", err)
		}
		requireNoAtomicTemps(t, dir)
	})
	t.Run("rename onto directory", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "destination")
		if err := os.Mkdir(target, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := AtomicWriteFile(target, 0o600, strings.NewReader("data")); err == nil {
			t.Fatal("rename over directory succeeded")
		}
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() {
			t.Fatal("destination directory was replaced")
		}
		requireNoAtomicTemps(t, dir)
	})
}
