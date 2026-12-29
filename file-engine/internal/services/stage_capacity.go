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
	inventory, ok := s.st.(storage.StageInventory)
	if !ok || tenant == "" {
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
func (s *UploadService) reserveBufferLocked(tenant string, size, sessions int64) error {
	limits := s.policy.StageLimits
	usage := s.buffers[tenant]
	if size > limits.TenantBytes-usage.Bytes || size > limits.VolumeBytes-s.bufferTotal.Bytes ||
		sessions > limits.TenantCount-usage.Sessions || sessions > limits.VolumeCount-s.bufferTotal.Sessions {
		observability.DefaultMetrics.IncRateLimitBlock("upload", "session_capacity")
		return storage.ErrStageCapacity
	}
	usage.Bytes += size
	usage.Sessions += sessions
	s.buffers[tenant] = usage
	s.bufferTotal.Bytes += size
	s.bufferTotal.Sessions += sessions
	return nil
}

func (s *UploadService) releaseBuffer(tenant string, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseBufferLocked(tenant, size)
}

func (s *UploadService) releaseBufferLocked(tenant string, size int64) {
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

// sessionIdleLimit bounds capacity retained by abandoned initiations.
const sessionIdleLimit = 30 * time.Minute

// Completing sessions are removed from resumable before upload begins. Their
// buffers remain charged until FinalizeResumableUpload returns.
func (s *UploadService) expireSessionsLocked(now time.Time) {
	for id, r := range s.resumable {
		if now.Before(r.ExpiresAt) {
			continue
		}
		if s.initIdempotency[r.InitKey].SessionID == id {
			delete(s.initIdempotency, r.InitKey)
		}
		delete(s.resumable, id)
		s.releaseBufferLocked(tenantFromPath(r.TargetPath), r.Offset)
	}
}

// One timer per service reclaims idle buffers even without incoming requests.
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
