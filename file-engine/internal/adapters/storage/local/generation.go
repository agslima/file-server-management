package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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

type generationReadFunc func([]byte) (int, error)

func (read generationReadFunc) Read(p []byte) (int, error) {
	return read(p)
}

func generationReader(ctx context.Context, src io.Reader) io.Reader {
	return generationReadFunc(func(p []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return src.Read(p)
	})
}

func checkGeneration(ctx context.Context, dir *os.File, name, tag string, id storage.PublicationIdentity) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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
	if _, err := io.Copy(h, generationReader(ctx, f)); err != nil {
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
	stage, dst, err := generationPaths(id)
	if err != nil {
		return err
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
	if err := checkGeneration(ctx, head, name, "head:"+id.Operation, id); err != nil {
		return err
	}
	return l.unlinkStage(ctx, stage, id)
}

func (l *LocalStorage) unlinkStage(ctx context.Context, stage string, id storage.PublicationIdentity) error {
	return l.unlinkVerifiedStage(ctx, stage, id, nil)
}

func (l *LocalStorage) unlinkVerifiedStage(ctx context.Context, stage string, id storage.PublicationIdentity, beforeUnlink func() error) error {
	dir, name, err := l.parent(stage, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	err = checkGeneration(ctx, dir, name, "stage:"+id.Operation, id)
	if beforeUnlink == nil && errors.Is(err, os.ErrNotExist) {
		return dir.Sync()
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if beforeUnlink != nil {
		if err := beforeUnlink(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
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

func generationPaths(id storage.PublicationIdentity) (string, string, error) {
	stage, err := objectPath(id.Stage)
	if err != nil || !strings.HasPrefix(stage, "quarantine/") || id.Operation == "" {
		return "", "", errGeneration
	}
	dst, err := objectPath(id.Destination)
	if err != nil || !strings.HasPrefix(dst, "tenants/") {
		return "", "", errGeneration
	}
	tenant, filename, ok := strings.Cut(strings.TrimPrefix(stage, "quarantine/"), "/")
	if !ok || tenant == "" || !strings.HasPrefix(dst, "tenants/"+tenant+"/") || strings.Contains(filename, "/") || !strings.HasPrefix(filename, id.Operation+"-") {
		return "", "", errGeneration
	}

	return stage, dst, nil
}

// DiscardUnpublished validates both names under the same lock as publication.
// An older, unrelated destination never authorizes removing that destination.
func (l *LocalStorage) DiscardUnpublished(ctx context.Context, id storage.PublicationIdentity) error {
	stage, dst, err := generationPaths(id)
	if err != nil {
		return err
	}
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	if err := l.excludePublishedHead(dst, id.Operation); err != nil {
		return err
	}
	return l.unlinkStage(ctx, stage, id)
}

func (l *LocalStorage) excludePublishedHead(dst, operation string) error {
	dir, name, err := l.parent(dst, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	f, err := openChild(dir, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeReadHandle(f)
	var tag [256]byte
	n, err := unix.Fgetxattr(int(f.Fd()), generationAttr, tag[:])
	if errors.Is(err, unix.ENODATA) {
		return nil
	}
	if err != nil {
		return err
	}
	if string(tag[:n]) == "head:"+operation {
		return errGeneration
	}
	return nil
}

// WithPublicationEvidence never writes an object. Keep the namespace stable
// through persistence so a move or replacement cannot invalidate the proof.
func (l *LocalStorage) WithPublicationEvidence(ctx context.Context, id storage.PublicationIdentity, expectAbsent bool, persist func() error) error {
	stage, dst, err := generationPaths(id)
	if err != nil {
		return err
	}
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	dir, name, err := l.parent(stage, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	if err := checkGeneration(ctx, dir, name, "stage:"+id.Operation, id); err != nil {
		return err
	}
	if err := l.verifyPublicationHead(ctx, dst, id, expectAbsent); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return persist()
}

func (l *LocalStorage) verifyPublicationHead(ctx context.Context, dst string, id storage.PublicationIdentity, expectAbsent bool) error {
	dir, name, err := l.parent(dst, false)
	if expectAbsent && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	if expectAbsent {
		var stat unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("fstatat publication head: %w", err)
		}
		return errGeneration
	}
	if err := checkGeneration(ctx, dir, name, "head:"+id.Operation, id); err != nil {
		return err
	}
	// The original writer may have failed to sync the rename.
	return dir.Sync()
}
