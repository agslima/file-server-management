package services

import (
	"context"
	"errors"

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
	s.mu.RLock()
	defer s.mu.RUnlock()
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
