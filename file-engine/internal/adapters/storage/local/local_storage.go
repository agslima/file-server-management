package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type LocalStorage struct {
	base   string
	limits storage.StageLimits
}

func New(base string) *LocalStorage {
	return &LocalStorage{base: base, limits: storage.DefaultStageLimits()}
}

// ConfigureStageLimits runs during startup before the adapter is shared.
func (l *LocalStorage) ConfigureStageLimits(limits storage.StageLimits) {
	l.limits = limits
}

func (l *LocalStorage) CreateFolder(_ context.Context, path string) error {
	p, err := objectPath(path)
	if err != nil {
		return err
	}
	dir, err := l.directory(p, true)
	if err != nil {
		return err
	}
	return dir.Close()
}

func (l *LocalStorage) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	return l.WriteGeneration(ctx, path, r, "")
}

func (l *LocalStorage) WriteGeneration(ctx context.Context, path string, r io.Reader, generation string) error {
	return l.writeGeneration(ctx, path, r, generation, nil)
}

func (l *LocalStorage) writeGeneration(ctx context.Context, path string, r io.Reader, generation string, beforeRename func(*os.File) error) error {
	p, err := objectPath(path)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	private, err := l.scratch()
	if err != nil {
		return err
	}
	defer closeReadHandle(private)
	tmp, tenant, err := l.newScratchFile(ctx, private, p)
	if err != nil {
		return err
	}
	tmpName := filepath.Base(tmp.Name())
	defer func() { _ = unix.Unlinkat(int(private.Fd()), tmpName, 0) }()
	if err := l.copyScratch(ctx, tmp, tenant, r); err != nil {
		_ = tmp.Close()
		return err
	}
	if beforeRename != nil {
		if err := beforeRename(tmp); err != nil {
			return errors.Join(err, tmp.Close())
		}
	}
	if generation != "" {
		if err := stampGeneration(tmp, generation); err != nil {
			return fmt.Errorf("stamp generation: %w", errors.Join(err, tmp.Close()))
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := lockDirectory(ctx, private); err != nil {
		return err
	}
	// Resolve the destination after the copy. A directory moved during the
	// stream must not carry this publication to a different object path.
	dir, name, err := l.parent(path, true)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.Renameat(int(private.Fd()), tmpName, int(dir.Fd()), name); err != nil {
		return &os.PathError{Op: "publish", Path: path, Err: err}
	}
	if generation != "" {
		return dir.Sync()
	}
	return nil
}

func (l *LocalStorage) Move(ctx context.Context, src, dst string) error {
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	from, source, err := l.parent(src, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(from)
	to, target, err := l.parent(dst, true)
	if err != nil {
		return err
	}
	defer closeReadHandle(to)
	if err := ctx.Err(); err != nil {
		return err
	}
	// Never expose a partial destination by copying after a failed rename.
	return unix.Renameat(int(from.Fd()), source, int(to.Fd()), target)
}

func (l *LocalStorage) Delete(ctx context.Context, path string) error {
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	dir, name, err := l.parent(path, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	// RemoveAll is rooted at the verified parent, even during a concurrent move.
	root, err := os.OpenRoot(dir.Name())
	if err != nil {
		return err
	}
	defer closeReadHandle(root)
	expected, err := dir.Stat()
	if err != nil {
		return err
	}
	actual, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(expected, actual) {
		return os.ErrPermission
	}
	return root.RemoveAll(name)
}

func (l *LocalStorage) Exists(_ context.Context, path string) (bool, error) {
	p, err := objectPath(path)
	if err != nil {
		return false, err
	}
	dir, err := l.directory(filepath.Dir(p), false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer closeReadHandle(dir)
	var info unix.Stat_t
	err = unix.Fstatat(int(dir.Fd()), filepath.Base(p), &info, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	return info.Mode&unix.S_IFMT != unix.S_IFLNK, nil
}

func (l *LocalStorage) List(_ context.Context, prefix string) ([]storage.ObjectInfo, error) {
	p, err := objectPath(prefix)
	if err != nil {
		return nil, err
	}
	dir, err := l.directory(p, false)
	if err != nil {
		return nil, err
	}
	defer closeReadHandle(dir)
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	out := make([]storage.ObjectInfo, 0, len(names))
	for _, name := range names {
		if p == "." && strings.EqualFold(name, scratchDir) {
			continue
		}
		item, err := listedObject(dir, prefix, name)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ELOOP) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func (l *LocalStorage) Open(_ context.Context, path string) (io.ReadCloser, error) {
	dir, name, err := l.parent(path, false)
	if err != nil {
		return nil, err
	}
	defer closeReadHandle(dir)
	return openChild(dir, name, unix.O_RDONLY, 0)
}

// Stat and checksum the same open object. Never reopen a listing by path.
func listedObject(dir *os.File, prefix, name string) (storage.ObjectInfo, error) {
	f, err := openChild(dir, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	defer closeReadHandle(f)
	info, err := f.Stat()
	if err != nil {
		return storage.ObjectInfo{}, err
	}
	item := storage.ObjectInfo{Path: filepath.Join(prefix, name), Size: info.Size(), IsDir: info.IsDir(), ModifiedAt: info.ModTime(), CreatedAt: info.ModTime()}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		item.Owner = strconv.FormatUint(uint64(stat.Uid), 10)
		item.Group = strconv.FormatUint(uint64(stat.Gid), 10)
	}
	if info.Mode().IsRegular() {
		h := sha256.New()
		if _, err := io.Copy(h, f); err == nil {
			item.Checksum = hex.EncodeToString(h.Sum(nil))
		}
	}
	return item, nil
}
