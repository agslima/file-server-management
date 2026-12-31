package local

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func TestReceiptsPersistReplacementAndSessionIndex(t *testing.T) {
	root := t.TempDir()
	key := strings.Repeat("0123456789abcdef", 4)
	emptyKey := strings.Repeat("b", 64)
	index := strings.Repeat("c", 64)
	dir := filepath.Join(root, scratchDir, "receipts")
	err := New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		if data, err := r.Read(key); err != nil || data != nil {
			t.Fatalf("missing receipt: data=%q error=%v", data, err)
		}
		if receipt, err := r.SessionReceipt(index); err != nil || receipt != "" {
			t.Fatalf("missing session index: receipt=%q error=%v", receipt, err)
		}
		if err := r.Replace(key, []byte("original receipt")); err != nil {
			t.Fatal(err)
		}
		old, err := os.Open(filepath.Join(dir, key))
		if err != nil {
			t.Fatal(err)
		}
		defer closeReadHandle(old)
		if err := r.Replace(key, []byte("replacement")); err != nil {
			t.Fatal(err)
		}
		// Replacement publishes a new inode instead of truncating an existing reader.
		if data, err := io.ReadAll(old); err != nil || string(data) != "original receipt" {
			t.Fatalf("replacement changed an open reader: data=%q error=%v", data, err)
		}
		if err := r.Replace(emptyKey, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.IndexSession(index, emptyKey); err != nil {
			t.Fatal(err)
		}
		return r.IndexSession(index, key)
	})
	if err != nil {
		t.Fatal(err)
	}

	// A new adapter and lock must observe both the replacement and the latest index.
	err = New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		if data, err := r.Read(key); err != nil || string(data) != "replacement" {
			t.Fatalf("reopened receipt: data=%q error=%v", data, err)
		}
		if data, err := r.Read(emptyKey); err != nil || data == nil || len(data) != 0 {
			t.Fatalf("empty receipt confused with missing: data=%v error=%v", data, err)
		}
		if receipt, err := r.SessionReceipt(index); err != nil || receipt != key {
			t.Fatalf("reopened session index: receipt=%q error=%v", receipt, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 3 {
			t.Fatalf("successful replacement left temporary files: entries=%v error=%v", entries, err)
		}
		for _, name := range []string{"tmp-abandoned", "unrelated", strings.Repeat("A", 64)} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		keys, err := r.Keys()
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, []string{key, emptyKey}) {
			t.Fatalf("inventory includes session indexes or unrelated files: %v", keys)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, key): 0o600} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s permissions=%o want %o", name, info.Mode().Perm(), mode)
		}
	}
}

func TestReceiptsRejectInvalidKeys(t *testing.T) {
	valid := strings.Repeat("0123456789abcdef", 4)
	err := New(t.TempDir()).WithReceipts(t.Context(), func(r storage.Receipts) error {
		for _, key := range []string{
			"", strings.Repeat("a", 63), strings.Repeat("a", 65),
			strings.Repeat("A", 64), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61),
			strings.Repeat("a", 63) + "/", strings.Repeat("a", 63) + "\x00",
		} {
			t.Run(key, func(t *testing.T) {
				if _, err := r.Read(key); !errors.Is(err, os.ErrInvalid) {
					t.Errorf("Read invalid key: %v", err)
				}
				if err := r.Replace(key, []byte("invalid")); !errors.Is(err, os.ErrInvalid) {
					t.Errorf("Replace invalid key: %v", err)
				}
				if _, err := r.SessionReceipt(key); !errors.Is(err, os.ErrInvalid) {
					t.Errorf("SessionReceipt invalid index: %v", err)
				}
				if err := r.IndexSession(key, valid); !errors.Is(err, os.ErrInvalid) {
					t.Errorf("IndexSession invalid index: %v", err)
				}
				if err := r.IndexSession(valid, key); !errors.Is(err, os.ErrInvalid) {
					t.Errorf("IndexSession invalid receipt: %v", err)
				}
			})
		}
		keys, err := r.Keys()
		if err != nil || len(keys) != 0 {
			t.Fatalf("invalid requests left receipts: keys=%v error=%v", keys, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReceiptsRejectCorruptSessionIndex(t *testing.T) {
	root := t.TempDir()
	index := strings.Repeat("d", 64)
	err := New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		name := filepath.Join(root, scratchDir, "receipts", "session-"+index)
		for _, data := range []string{"", "../outside", strings.Repeat("A", 64), strings.Repeat("a", 64) + "\n"} {
			if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if receipt, err := r.SessionReceipt(index); !errors.Is(err, os.ErrInvalid) || receipt != "" {
				t.Fatalf("corrupt session %q accepted: receipt=%q error=%v", data, receipt, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReceiptsDoNotFollowSymlinks(t *testing.T) {
	root := t.TempDir()
	key := strings.Repeat("e", 64)
	outside := filepath.Join(t.TempDir(), "sentinel")
	if err := os.WriteFile(outside, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	err := New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		dir := filepath.Join(root, scratchDir, "receipts")
		for _, name := range []string{key, "session-" + key} {
			if err := os.Symlink(outside, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.Read(key); !errors.Is(err, unix.ELOOP) {
			t.Fatalf("receipt read followed symlink: %v", err)
		}
		if _, err := r.SessionReceipt(key); !errors.Is(err, unix.ELOOP) {
			t.Fatalf("session lookup followed symlink: %v", err)
		}
		if err := r.Replace(key, []byte("safe replacement")); err != nil {
			t.Fatal(err)
		}
		if err := r.IndexSession(key, key); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{key, "session-" + key} {
			info, err := os.Lstat(filepath.Join(dir, name))
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("replacement is not a regular file: info=%v error=%v", info, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != key {
		t.Fatalf("symlink target changed: data=%q error=%v", data, err)
	}
}

func TestReceiptsFailedRenameCleansTemporaryFile(t *testing.T) {
	root := t.TempDir()
	key := strings.Repeat("f", 64)
	err := New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		dir := filepath.Join(root, scratchDir, "receipts")
		if err := os.Mkdir(filepath.Join(dir, key), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Read(key); !errors.Is(err, unix.EISDIR) {
			t.Fatalf("directory read error lost: %v", err)
		}
		if err := r.Replace(key, []byte("cannot replace directory")); !errors.Is(err, unix.EISDIR) {
			t.Fatalf("rename error lost: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != key || !entries[0].IsDir() {
			t.Fatalf("failed replacement left scratch data or changed target: entries=%v error=%v", entries, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReceiptsClosedDirectoryErrors(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Close(); err != nil {
		t.Fatal(err)
	}
	r := receipts{dir: dir}
	key := strings.Repeat("a", 64)
	if _, err := r.Read(key); !errors.Is(err, unix.EBADF) {
		t.Errorf("Read closed directory: %v", err)
	}
	if err := r.Replace(key, []byte("data")); !errors.Is(err, unix.EBADF) {
		t.Errorf("Replace closed directory: %v", err)
	}
	if _, err := r.Keys(); err == nil {
		t.Error("Keys accepted a closed directory")
	}
	if err := lockDirectory(t.Context(), dir); !errors.Is(err, unix.EBADF) {
		t.Errorf("lock closed directory: %v", err)
	}
}

func TestWithReceiptsCallbackErrorReleasesLock(t *testing.T) {
	root := t.TempDir()
	key := strings.Repeat("a", 64)
	rejected := errors.New("callback rejected")
	err := New(root).WithReceipts(t.Context(), func(r storage.Receipts) error {
		if err := r.Replace(key, []byte("persisted before callback error")); err != nil {
			t.Fatal(err)
		}
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("callback error lost: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err = New(root).WithReceipts(ctx, func(r storage.Receipts) error {
		data, err := r.Read(key)
		if err != nil || string(data) != "persisted before callback error" {
			t.Fatalf("callback error rolled back a committed write: data=%q error=%v", data, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("callback error leaked lock: %v", err)
	}
}

func TestWithReceiptsCancellationWhileLocked(t *testing.T) {
	root := t.TempDir()
	err := New(root).WithReceipts(t.Context(), func(storage.Receipts) error {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		err := New(root).WithReceipts(ctx, func(storage.Receipts) error {
			t.Fatal("second adapter entered locked receipt directory")
			return nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting for receipt lock ignored deadline: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := New(root).WithReceipts(ctx, func(storage.Receipts) error { return nil }); err != nil {
		t.Fatalf("receipt lock not released: %v", err)
	}
}

func TestReceiptLocksRejectCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	st := New(t.TempDir())
	if err := st.WithReceipts(ctx, func(storage.Receipts) error {
		t.Fatal("canceled receipt callback ran")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("receipt cancellation lost: %v", err)
	}
	if dir, err := st.lockNamespace(ctx); !errors.Is(err, context.Canceled) || dir != nil {
		if dir != nil {
			closeReadHandle(dir)
		}
		t.Fatalf("namespace cancellation lost: dir=%v error=%v", dir, err)
	}
}

func TestWithReceiptsRejectsUnsafeDirectories(t *testing.T) {
	for _, kind := range []string{"invalid-root", "file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			if kind == "invalid-root" {
				root = ""
			} else {
				private, err := New(root).scratch()
				if err != nil {
					t.Fatal(err)
				}
				closeReadHandle(private)
				name := filepath.Join(root, scratchDir, "receipts")
				if kind == "file" {
					err = os.WriteFile(name, nil, 0o600)
				} else {
					err = os.Symlink(t.TempDir(), name)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			err := New(root).WithReceipts(t.Context(), func(storage.Receipts) error {
				t.Fatal("unsafe receipt directory accepted")
				return nil
			})
			if err == nil {
				t.Fatal("expected receipt directory error")
			}
		})
	}
	if dir, err := New("").lockNamespace(t.Context()); !errors.Is(err, os.ErrInvalid) || dir != nil {
		if dir != nil {
			closeReadHandle(dir)
		}
		t.Fatalf("namespace scratch error lost: dir=%v error=%v", dir, err)
	}
}
