package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Ownership follows the exact inode through rename and vanishes with it.
// The private temporary file is already locked when the name becomes visible.
const stageOwnerAttr = "user.fsm.stage-owner"

type stageLease struct {
	*os.File
	store *LocalStorage
}

func (l *LocalStorage) WriteOwnedStage(ctx context.Context, name string, src io.Reader, operation string, owner func() ([]byte, error)) (storage.StageLease, error) {
	stage, err := objectPath(name)
	if err != nil || !strings.HasPrefix(stage, "quarantine/") || operation == "" {
		return nil, errGeneration
	}
	var lease *stageLease
	err = l.writeGeneration(ctx, name, src, "stage:"+operation, func(tmp *os.File) error {
		raw, err := owner()
		if err != nil {
			return err
		}
		fd := int(tmp.Fd())
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			return err
		}
		if err := unix.Fsetxattr(fd, stageOwnerAttr, raw, unix.XATTR_CREATE); err != nil {
			return err
		}
		// Preserve the same open file description (and flock) across close.
		dup, err := unix.FcntlInt(tmp.Fd(), unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			return err
		}
		lease = &stageLease{File: os.NewFile(uintptr(dup), name), store: l}
		return nil
	})
	if err != nil {
		if lease != nil {
			err = errors.Join(err, lease.Close())
		}
		return nil, err
	}
	return lease, nil
}

func (l *LocalStorage) ClaimStage(ctx context.Context, name string) (storage.StageLease, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	stage, err := objectPath(name)
	if err != nil || !strings.HasPrefix(stage, "quarantine/") {
		return nil, nil, errGeneration
	}
	dir, base, err := l.parent(stage, false)
	if err != nil {
		return nil, nil, err
	}
	defer closeReadHandle(dir)
	f, err := openChild(dir, base, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	raw, err := lockStageOwner(f)
	if err != nil {
		return nil, nil, errors.Join(err, f.Close())
	}
	return &stageLease{File: f, store: l}, raw, nil
}

func lockStageOwner(f *os.File) ([]byte, error) {
	fd := int(f.Fd())
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("lock stage owner: %w", err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("stat locked stage: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return nil, errGeneration
	}
	size, err := unix.Fgetxattr(fd, stageOwnerAttr, nil)
	if err != nil {
		return nil, fmt.Errorf("get stage owner attribute size: %w", err)
	}
	if size <= 0 || size > 65536 {
		return nil, errGeneration
	}
	data := make([]byte, size)
	n, err := unix.Fgetxattr(fd, stageOwnerAttr, data)
	if err != nil {
		return nil, fmt.Errorf("read stage owner attribute: %w", err)
	}
	return data[:n], nil
}

func (l *stageLease) SaveOwner(raw []byte) error {
	if err := unix.Fsetxattr(int(l.Fd()), stageOwnerAttr, raw, unix.XATTR_REPLACE); err != nil {
		return err
	}
	return l.Sync()
}

// The list may be stale. Recheck the leased inode, TTL, publication head and
// generation under the same lock as rename and unlink.
func (l *stageLease) DiscardExpired(ctx context.Context, id storage.PublicationIdentity, cutoff time.Time, beforeUnlink func() error) error {
	return l.withCurrentStage(ctx, id, func(stage string, info os.FileInfo) error {
		if info.ModTime().IsZero() || info.ModTime().After(cutoff) {
			return errGeneration
		}
		return l.store.unlinkVerifiedStage(ctx, stage, id, beforeUnlink)
	})
}

// WithUnpublishedStage permits an unrelated destination. Receipt closure
// still uses WithPublicationEvidence and requires an absent destination.
func (l *stageLease) WithUnpublishedStage(ctx context.Context, id storage.PublicationIdentity, persist func() error) error {
	return l.withCurrentStage(ctx, id, func(stage string, _ os.FileInfo) error {
		dir, name, err := l.store.parent(stage, false)
		if err != nil {
			return err
		}
		defer closeReadHandle(dir)
		if err := checkGeneration(ctx, dir, name, "stage:"+id.Operation, id); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return persist()
	})
}

func (l *stageLease) withCurrentStage(ctx context.Context, id storage.PublicationIdentity, apply func(string, os.FileInfo) error) error {
	stage, dst, err := generationPaths(id)
	if err != nil {
		return err
	}
	lock, err := l.store.lockNamespace(ctx)
	if err != nil {
		return err
	}
	defer closeReadHandle(lock)
	dir, base, err := l.store.parent(stage, false)
	if err != nil {
		return err
	}
	defer closeReadHandle(dir)
	current, err := openChild(dir, base, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer closeReadHandle(current)
	info, err := current.Stat()
	if err != nil {
		return err
	}
	pinned, err := l.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, pinned) {
		return errGeneration
	}
	if err := l.store.excludePublishedHead(dst, id.Operation); err != nil {
		return err
	}
	return apply(stage, info)
}
