package local

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Separate directory locks let a journal owner publish and retire while
// ordinary writers hold the namespace lock only for the final mutation.
// Closing the directory descriptor releases ownership even after a crash.
func lockDirectory(ctx context.Context, dir *os.File) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (l *LocalStorage) lockNamespace(ctx context.Context) (*os.File, error) {
	dir, err := l.scratch()
	if err != nil {
		return nil, err
	}
	if err := lockDirectory(ctx, dir); err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return dir, nil
}

type receipts struct{ dir *os.File }

func (l *LocalStorage) WithReceipts(ctx context.Context, fn func(storage.Receipts) error) error {
	private, err := l.scratch()
	if err != nil {
		return err
	}
	defer closeReadHandle(private)
	dir, err := childDir(private, "receipts", true, 0o700)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	if err := private.Sync(); err != nil {
		return err
	}
	if err := lockDirectory(ctx, dir); err != nil {
		return err
	}
	return fn(receipts{dir})
}

func validKey(key string) bool { return len(key) == 64 && strings.Trim(key, "0123456789abcdef") == "" }

func (r receipts) Read(key string) ([]byte, error) {
	if !validKey(key) {
		return nil, os.ErrInvalid
	}
	return r.readFile(key)
}

func (r receipts) SessionReceipt(index string) (string, error) {
	if !validKey(index) {
		return "", os.ErrInvalid
	}
	data, err := r.readFile("session-" + index)
	if err != nil || data == nil {
		return "", err
	}
	if !validKey(string(data)) {
		return "", os.ErrInvalid
	}
	return string(data), nil
}

func (r receipts) IndexSession(index, receipt string) error {
	if !validKey(index) || !validKey(receipt) {
		return os.ErrInvalid
	}
	return r.replaceFile("session-"+index, []byte(receipt))
}

func (r receipts) readFile(key string) ([]byte, error) {
	f, err := openChild(r.dir, key, unix.O_RDONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer closeReadHandle(f)
	return io.ReadAll(f)
}

func (r receipts) Replace(key string, data []byte) error {
	if !validKey(key) {
		return os.ErrInvalid
	}
	return r.replaceFile(key, data)
}

func (r receipts) replaceFile(key string, data []byte) error {
	name := "tmp-" + rand.Text()
	f, err := openChild(r.dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fd := int(r.dir.Fd())
	defer func() { _ = unix.Unlinkat(fd, name, 0) }()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := unix.Renameat(fd, name, fd, key); err != nil {
		return err
	}
	return r.dir.Sync()
}

func (r receipts) Keys() ([]string, error) {
	names, err := r.dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	keys := names[:0]
	for _, name := range names {
		if validKey(name) {
			keys = append(keys, name)
		}
	}
	return keys, nil
}
