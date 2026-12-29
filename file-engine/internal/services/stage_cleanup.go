package services

import (
	"context"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Caller holds mu or policyGate for reading. Both governance writers take
// both locks. Bind the effective tenant policy and this path's hold only.
func (s *UploadService) stagePolicyHash(m UploadMetadata) string {
	p := GovernancePolicy{
		Tenants:   map[string]TenantGovernancePolicy{m.TenantID: s.tenantGovernancePolicy(m.TenantID)},
		Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: s.governance.Lifecycle.QuarantineTTLSeconds},
	}
	if s.pathUnderLegalHold(m.Path) {
		p.PathHolds = []string{m.Path}
	}
	return "v2:" + governancePolicyHash(p)
}

func (s *UploadService) stagePolicyMatches(owner *ownedStage) bool {
	if owner.PolicyHash == s.stagePolicyHash(owner.Meta) {
		return true
	}
	// An unversioned legacy record may only match the original full policy.
	return len(owner.PolicyHash) == 64 && owner.PolicyHash == governancePolicyHash(s.governance)
}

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
		if !s.stagePolicyMatches(owner) || s.retirementBlocked(m, time.Now().UTC()) {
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
	s.finishStageDLQLocked(m)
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
