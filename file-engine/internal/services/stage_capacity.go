package services

import (
	"context"
	"errors"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type bufferUsage struct {
	Bytes    int64 `json:"bytes"`
	Sessions int64 `json:"sessions"`
}

type StageCapacity struct {
	storage.StageUsage
	TenantBuffer  bufferUsage `json:"tenant_buffer"`
	ProcessBuffer bufferUsage `json:"process_buffer"`
}

func (s *UploadService) StageCapacity(ctx context.Context, target string) (StageCapacity, error) {
	tenant := tenantFromPath(target)
	if tenant == "" {
		return StageCapacity{}, errors.New("invalid tenant path")
	}
	inventory, ok := s.st.(storage.StageInventory)
	if !ok {
		return StageCapacity{}, errors.New("stage inventory unavailable")
	}
	usage, err := inventory.StageUsage(ctx, tenant)
	if err != nil {
		return StageCapacity{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireSessionsLocked(time.Now())
	return StageCapacity{usage, s.buffers[tenant], s.bufferTotal}, nil
}

// Session buffers are process-local. Keep the charge through completion
// because the upload reader still references the same backing array.
func (s *UploadService) reserveBufferLocked(tenant string, size, sessions int64, now time.Time) error {
	limits := s.policy.StageLimits
	exceeded := func() bool {
		usage := s.buffers[tenant]
		return size > limits.TenantBytes-usage.Bytes || size > limits.VolumeBytes-s.bufferTotal.Bytes ||
			sessions > limits.TenantCount-usage.Sessions || sessions > limits.VolumeCount-s.bufferTotal.Sessions
	}
	if exceeded() {
		s.expireSessionsLocked(now)
	}
	if exceeded() {
		observability.DefaultMetrics.IncRateLimitBlock("upload", "session_capacity")
		return storage.ErrStageCapacity
	}
	usage := s.buffers[tenant]
	usage.Bytes += size
	usage.Sessions += sessions
	s.buffers[tenant] = usage
	s.bufferTotal.Bytes += size
	s.bufferTotal.Sessions += sessions
	return nil
}

func (s *UploadService) removeSessionLocked(id string, r *resumableUpload) {
	delete(s.resumable, id)
	tenant, size := tenantFromPath(r.TargetPath), r.Offset
	usage := s.buffers[tenant]
	usage.Bytes -= size
	usage.Sessions--
	if usage.Sessions == 0 {
		delete(s.buffers, tenant)
	} else {
		s.buffers[tenant] = usage
	}
	s.bufferTotal.Bytes -= size
	s.bufferTotal.Sessions--
}

const sessionIdleLimit = 30 * time.Minute

var (
	ErrSessionSealed = errors.New("resumable session sealed for completion")
	errTenantQuota   = errors.New("tenant quota exceeded")
	errTenantRate    = errors.New("tenant upload rate limit exceeded")
)

// Only the admission phase may authorize a retry with the same buffer.
type admissionThrottle struct{ error }

func (e admissionThrottle) Unwrap() error { return e.error }

func admissionError(err error) error {
	if errors.Is(err, storage.ErrStageCapacity) || errors.Is(err, errTenantQuota) || errors.Is(err, errTenantRate) {
		return admissionThrottle{err}
	}
	return err
}

func IsAdmissionThrottle(err error) bool {
	var throttle admissionThrottle
	return errors.As(err, &throttle)
}

func (s *UploadService) expireSessionLocked(id string, now time.Time) bool {
	r := s.resumable[id]
	if r == nil || r.Finalizing || now.Before(r.ExpiresAt) {
		return false
	}
	if s.initIdempotency[r.InitKey].SessionID == id {
		delete(s.initIdempotency, r.InitKey)
	}
	s.removeSessionLocked(id, r)
	return true
}

func (s *UploadService) expireSessionsLocked(now time.Time) {
	for id := range s.resumable {
		s.expireSessionLocked(id, now)
	}
}

// At most one outstanding timer per service, independent of chunk rate.
func (s *UploadService) scheduleSessionSweepLocked() {
	if s.sweepScheduled || len(s.resumable) == 0 {
		return
	}
	s.sweepScheduled = true
	time.AfterFunc(time.Minute, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.sweepScheduled = false
		s.expireSessionsLocked(time.Now())
		s.scheduleSessionSweepLocked()
	})
}
