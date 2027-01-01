package local

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestNewLocalFsValidationAndNormalization(t *testing.T) {
	if got, err := NewLocalFs(""); got != nil || err == nil {
		t.Fatalf("empty base: adapter=%v, error=%v", got, err)
	}
	t.Chdir(t.TempDir())
	got, err := NewLocalFs("nested/../root")
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs("root")
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseRoot != want {
		t.Fatalf("base=%q, want %q", got.BaseRoot, want)
	}
}

func TestNewLocalFsUnavailableWorkingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "removed")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if got, err := NewLocalFs("relative"); got != nil || err == nil {
		t.Fatalf("removed working directory: adapter=%v, error=%v", got, err)
	}
}

func TestLocalFsRejectsTraversal(t *testing.T) {
	l := &LocalFs{BaseRoot: t.TempDir()}
	for name, call := range map[string]func() error{
		"create": func() error { return l.CreateFolder(t.Context(), "..", "escape") },
		"write":  func() error { return l.AtomicWriteFile(t.Context(), 0o600, []byte("data"), "..", "escape") },
		"move source": func() error {
			return l.MoveUploadedFile(t.Context(), []string{"..", "escape"}, []string{"safe"})
		},
		"move destination": func() error {
			return l.MoveUploadedFile(t.Context(), []string{"safe"}, []string{"..", "escape"})
		},
		"exists": func() error { _, err := l.Exists("..", "escape"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil || !strings.Contains(err.Error(), "outside base") {
				t.Fatalf("error=%v, want path rejection", err)
			}
		})
	}
	entries, err := os.ReadDir(l.BaseRoot)
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected operations modified root: %v, %v", entries, err)
	}
}

func TestLocalFsExists(t *testing.T) {
	l := &LocalFs{BaseRoot: t.TempDir()}
	if found, err := l.Exists("missing"); found || err != nil {
		t.Fatalf("missing: found=%v, error=%v", found, err)
	}
	if err := l.AtomicWriteFile(t.Context(), 0o640, []byte("data"), "file"); err != nil {
		t.Fatal(err)
	}
	if found, err := l.Exists("file"); !found || err != nil {
		t.Fatalf("existing: found=%v, error=%v", found, err)
	}
	if found, err := l.Exists("invalid\x00name"); found || err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid path: found=%v, error=%v", found, err)
	}
}

func TestLocalFsMoveFailuresPreserveSource(t *testing.T) {
	l := &LocalFs{BaseRoot: t.TempDir()}
	if err := l.AtomicWriteFile(t.Context(), 0o600, []byte("original"), "source"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.BaseRoot, "blocked"), []byte("parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(l.BaseRoot, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dst := range [][]string{{"blocked", "file"}, {"directory"}} {
		if err := l.MoveUploadedFile(t.Context(), []string{"source"}, dst); err == nil {
			t.Fatalf("move to %v succeeded", dst)
		}
		got, err := os.ReadFile(filepath.Join(l.BaseRoot, "source"))
		if err != nil || string(got) != "original" {
			t.Fatalf("failed move lost source: %q, %v", got, err)
		}
	}
	if err := l.MoveUploadedFile(t.Context(), []string{"missing"}, []string{"new"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source: %v", err)
	}
}

func TestLocalFsCrossDeviceMove(t *testing.T) {
	// Linux CI exposes a separate memory filesystem here. Exercise the real
	// rename-to-copy fallback without replacing production filesystem calls.
	destination, err := os.MkdirTemp("/dev/shm", "localfs-move-")
	if err != nil {
		t.Skipf("separate filesystem unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(destination) })
	source := t.TempDir()
	probe := filepath.Join(source, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(probe, filepath.Join(destination, "probe")); err == nil {
		t.Skip("temporary directories are on the same filesystem")
	} else if !errors.Is(err, syscall.EXDEV) {
		t.Fatalf("cross-device probe: %v", err)
	}
	l := &LocalFs{BaseRoot: string(filepath.Separator)}
	from := filepath.Join(source, "file")
	to := filepath.Join(destination, "file")
	if err := os.WriteFile(from, []byte("complete payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := l.MoveUploadedFile(t.Context(), []string{from}, []string{to}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(to)
	if err != nil || string(got) != "complete payload" {
		t.Fatalf("copied content=%q, error=%v", got, err)
	}
	if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source after successful copy: %v", err)
	}
	if err := l.MoveUploadedFile(t.Context(), []string{source}, []string{filepath.Join(destination, "directory-copy")}); err == nil {
		t.Fatal("copying directory as file succeeded")
	}
}
