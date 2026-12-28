package local

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Only this volume-root component is reserved. Identically named tenant
// objects, including ordinary .tmp-* files, remain valid.
const scratchDir = ".fsm-private"

func objectPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	p = filepath.Clean(strings.TrimLeft(p, "/"))
	first, _, _ := strings.Cut(p, "/")
	if !filepath.IsLocal(p) || strings.EqualFold(first, scratchDir) {
		return "", os.ErrPermission
	}
	return p, nil
}

// Pin each directory before opening the next. Never follow an object-tree
// symlink into the scratch namespace, even if the parent is renamed.
func (l *LocalStorage) directory(path string, create bool) (*os.File, error) {
	base, err := filepath.Abs(l.base)
	if err != nil || l.base == "" || base == "/" {
		return nil, os.ErrInvalid
	}
	if create {
		if err := os.MkdirAll(base, 0o750); err != nil { // #nosec G703 -- only the operator-configured volume root, before object path traversal
			return nil, err
		}
	}
	dir, err := os.OpenFile(base, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0) // #nosec G304 G703 -- trusted volume root only, final symlinks rejected
	if err != nil {
		return nil, err
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "." {
			continue
		}
		next, err := childDir(dir, part, create, 0o750)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func childDir(dir *os.File, name string, create bool, mode uint32) (*os.File, error) {
	if create {
		err := unix.Mkdirat(int(dir.Fd()), name, mode)
		if err == nil {
			// Persist the new directory entry before storing a journal or generation below it.
			if err := dir.Sync(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, unix.EEXIST) {
			return nil, &os.PathError{Op: "mkdirat", Path: name, Err: err}
		}
	}
	return openChild(dir, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
}

func openChild(dir *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), nil
}

func (l *LocalStorage) parent(path string, create bool) (*os.File, string, error) {
	p, err := objectPath(path)
	if err != nil || p == "." {
		return nil, "", os.ErrPermission
	}
	dir, err := l.directory(filepath.Dir(p), create)
	return dir, filepath.Base(p), err
}

func (l *LocalStorage) scratch() (*os.File, error) {
	base, err := l.directory(".", true)
	if err != nil {
		return nil, err
	}
	defer closeReadHandle(base)
	dir, err := childDir(base, scratchDir, true, 0o700)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err != nil {
		_ = dir.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() || info.Mode().Perm() != 0o700 {
		_ = dir.Close()
		return nil, errors.New("local scratch directory must be owned by File Engine with mode 0700")
	}
	return dir, nil
}

// Read-only handles have no pending writes. Closing one must not turn a
// committed rename into an apparent publication failure.
func closeReadHandle(handle io.Closer) { _ = handle.Close() }
