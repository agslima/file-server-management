package local

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const reservationPrefix = "stage-"

func reservationKey(tenant string) string {
	return fmt.Sprintf("%s%x-", reservationPrefix, sha256.Sum256([]byte(tenant)))
}

// StageUsage reads inventory under the same namespace lock as reservations.
// Rename transfers the charge from scratch to quarantine in one operation.
func (l *LocalStorage) StageUsage(ctx context.Context, tenant string) (storage.StageUsage, error) {
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return storage.StageUsage{}, err
	}
	defer closeReadHandle(lock)
	return l.stageUsageLocked(ctx, lock, tenant)
}

func (l *LocalStorage) stageUsageLocked(ctx context.Context, private *os.File, tenant string) (storage.StageUsage, error) {
	u := storage.StageUsage{Limits: l.limits}
	key := reservationKey(tenant)
	err := walkSizes(ctx, private, func(name string, st unix.Stat_t) error {
		if !strings.HasPrefix(name, reservationPrefix) {
			return nil
		}
		return charge(&u, st.Size, strings.HasPrefix(name, key), true, time.Unix(st.Mtim.Sec, st.Mtim.Nsec))
	})
	if err != nil {
		return u, err
	}
	root, err := l.directory("quarantine", false)
	if errors.Is(err, os.ErrNotExist) {
		return u, nil
	}
	if err != nil {
		return u, err
	}
	defer closeReadHandle(root)
	err = walkSizes(ctx, root, func(name string, st unix.Stat_t) error {
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return nil
		}
		dir, err := childDir(root, name, false, 0)
		if err != nil {
			return err
		}
		defer closeReadHandle(dir)
		return walkSizes(ctx, dir, func(_ string, st unix.Stat_t) error {
			if st.Mode&unix.S_IFMT != unix.S_IFREG {
				return nil
			}
			return charge(&u, st.Size, name == tenant, false, time.Unix(st.Mtim.Sec, st.Mtim.Nsec))
		})
	})
	return u, err
}

// List hashes object contents. Admission only needs metadata, including
// for stages whose owner is busy, missing or unreadable.
func walkSizes(ctx context.Context, dir *os.File, visit func(string, unix.Stat_t) error) error {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		var st unix.Stat_t
		err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return err
		}
		if err := visit(name, st); err != nil {
			return err
		}
	}
	return nil
}

func (l *LocalStorage) newScratchFile(ctx context.Context, private *os.File, p string) (*os.File, string, error) {
	name := rand.Text()
	tenant := ""
	if rest, ok := strings.CutPrefix(p, "quarantine/"); ok {
		tenant, _, _ = strings.Cut(rest, "/")
		lock, err := l.lockNamespace(ctx)
		if err != nil {
			return nil, "", err
		}
		defer closeReadHandle(lock)
		u, err := l.stageUsageLocked(ctx, lock, tenant)
		if err != nil {
			return nil, "", err
		}
		if u.TenantCount >= l.limits.TenantCount || u.VolumeCount >= l.limits.VolumeCount {
			return nil, "", storage.ErrStageCapacity
		}
		name = reservationKey(tenant) + name
	}
	f, err := openChild(private, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	return f, tenant, err
}

func (l *LocalStorage) copyScratch(ctx context.Context, tmp *os.File, tenant string, src io.Reader) error {
	if tenant == "" {
		_, err := io.Copy(tmp, src)
		return err
	}
	var written, reserved int64
	reader := generationReadFunc(func(p []byte) (int, error) {
		n, err := src.Read(p)
		if int64(n) > reserved-written {
			size, e := l.reserveGrowth(ctx, tmp, tenant, reserved, int64(n)-(reserved-written))
			if e != nil {
				return 0, e
			}
			reserved = size
		}
		written += int64(n)
		return n, err
	})
	n, err := io.Copy(tmp, reader)
	if err != nil {
		return err
	}
	return tmp.Truncate(n)
}

// A sparse extension charges the next block before any of its bytes reach
// disk. Never wait on the client, scanner or service locks with flock held.
func (l *LocalStorage) reserveGrowth(ctx context.Context, tmp *os.File, tenant string, current, need int64) (int64, error) {
	lock, err := l.lockNamespace(ctx)
	if err != nil {
		return 0, err
	}
	defer closeReadHandle(lock)
	u, err := l.stageUsageLocked(ctx, lock, tenant)
	if err != nil {
		return 0, err
	}
	free := min(l.limits.VolumeBytes-u.VolumeBytes, l.limits.TenantBytes-u.TenantBytes)
	if free < need {
		return 0, storage.ErrStageCapacity
	}
	next := current + min(free, max(need, 1<<20))
	if err := tmp.Truncate(next); err != nil {
		return 0, fmt.Errorf("truncate scratch file: %w", err)
	}
	return next, nil
}

func charge(u *storage.StageUsage, size int64, sameTenant, scratch bool, modified time.Time) error {
	if size < 0 || size > math.MaxInt64-u.VolumeBytes {
		return storage.ErrStageCapacity
	}
	u.VolumeBytes += size
	u.VolumeCount++
	if sameTenant {
		u.TenantBytes += size
		u.TenantCount++
		if scratch {
			u.ReservedBytes += size
			u.Reservations++
		}
		u.OldestSeconds = max(u.OldestSeconds, int64(time.Since(modified)/time.Second))
	}
	return nil
}
