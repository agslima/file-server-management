package services

import (
	"context"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Claim the inode before trusting its durable owner. A stale listing or a
// busy stage is a skip, never a reason to fall back to age-only deletion.
func (s *UploadService) discardTerminalStage(ctx context.Context, stage string, cutoff time.Time) bool {
	owner, err := s.claimStage(ctx, stage)
	if err != nil {
		return false
	}
	defer owner.release()
	if owner.State == stagePending {
		return false
	}
	m := owner.Meta
	s.mu.Lock()
	if s.committing[m.Path] != nil || s.committing[stage] != nil {
		s.mu.Unlock()
		return false
	}
	release := s.reserveLocked(m.Path, stage)
	s.mu.Unlock()
	defer release()
	attempts := owner.CleanupAttempts
	err = s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		if err := owner.checkUnpublished(j); err != nil {
			return err
		}
		s.policyGate.RLock()
		defer s.policyGate.RUnlock()
		if owner.PolicyHash != governancePolicyHash(s.governance) || s.retirementBlocked(m, time.Now().UTC()) {
			return errReceiptMismatch
		}
		return owner.lease.DiscardExpired(ctx, owner.identity(), cutoff, owner.recordAttempt)
	})
	if s.log != nil && owner.CleanupAttempts > attempts {
		s.log.Event("info", "upload.stage.cleanup", map[string]any{"tenant_id": m.TenantID, "operation_id": m.OperationID, "attempt": owner.CleanupAttempts, "deleted": err == nil})
	}
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.metadata[m.Path]; ok && current.StagePath == stage && current.ScanStatus == ports.MalwareStatusQuarantined {
		delete(s.metadata, m.Path)
	}
	s.updateOperationalMetricsLocked()
	return true
}

func (o *ownedStage) recordAttempt() error {
	o.CleanupAttempts++
	o.RecentAttempts = append(o.RecentAttempts, time.Now().UTC())
	if len(o.RecentAttempts) > retirementLimit {
		o.RecentAttempts = o.RecentAttempts[1:]
	}
	return o.persist()
}
