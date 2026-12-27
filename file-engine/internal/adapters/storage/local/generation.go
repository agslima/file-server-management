package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const generationAttr = "user.fsm.generation"

var errGeneration = errors.New("publication generation cannot be verified")

func stampGeneration(f *os.File, generation string) error {
	if err := unix.Fsetxattr(int(f.Fd()), generationAttr, []byte(generation), unix.XATTR_CREATE); err != nil {
		return err
	}
	return f.Sync()
}

func checkGeneration(dir *os.File, name, tag string, id storage.PublicationIdentity) error {
	f, err := openChild(dir, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer closeReadHandle(f)
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != id.Size {
		return errGeneration
	}
	var stat unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return err
	}
	if stat.Nlink != 1 {
		return errGeneration
	}
	value := make([]byte, len(tag))
	n, err := unix.Fgetxattr(int(f.Fd()), generationAttr, value)
	if err != nil || string(value[:n]) != tag {
		return errGeneration
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != id.Digest {
		return errGeneration
	}
	return nil
}

// RetireGeneration never follows a replacement name or recursively deletes.
// All File Engine rename, move and delete operations share this volume lock.
func (l *LocalStorage) RetireGeneration(ctx context.Context, id storage.PublicationIdentity) error {
	stage, err := objectPath(id.Stage)
	if err != nil || !strings.HasPrefix(stage, "quarantine/") || id.Operation == "" {
		return errGeneration
	}
	dst, err := objectPath(id.Destination)
	if err != nil || !strings.HasPrefix(dst, "tenants/") {
		return errGeneration
	}
	tenant, filename, ok := strings.Cut(strings.TrimPrefix(stage, "quarantine/"), "/")
	if !ok || tenant == "" || !strings.HasPrefix(dst, "tenants/"+tenant+"/") || strings.Contains(filename, "/") || !strings.HasPrefix(filename, id.Operation+"-") {
		return errGeneration
	}
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	head, name, err := l.parent(dst, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(head)
	if err := checkGeneration(head, name, "head:"+id.Operation, id); err != nil {
		return err
	}
	return l.unlinkStage(ctx, stage, id)
}

func (l *LocalStorage) unlinkStage(ctx context.Context, stage string, id storage.PublicationIdentity) error {
	dir, name, err := l.parent(stage, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	err = checkGeneration(dir, name, "stage:"+id.Operation, id)
	if errors.Is(err, os.ErrNotExist) {
		return dir.Sync()
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	fd := int(dir.Fd())
	if err := unix.Unlinkat(fd, name, 0); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	var stat unix.Stat_t
	if err := unix.Fstatat(fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
		return errGeneration
	}
	return nil
}
