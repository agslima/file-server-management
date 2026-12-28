package services

import (
	"context"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// The listing is only a hint. Revalidate ownership after reserving both
// paths, so an old listing cannot select a replacement or an active scan.
func (s *UploadService) terminalStageTargets() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	targets := make(map[string]string)
	for path, m := range s.metadata {
		if m.terminalQuarantine {
			targets[m.StagePath] = path
		}
	}
	return targets
}

func (s *UploadService) claimTerminalStage(target, stage string) (UploadMetadata, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.metadata[target]
	if !ok || m.StagePath != stage || m.Path != target || m.ScanStatus != ports.MalwareStatusQuarantined || !m.terminalQuarantine || m.CleanupPending {
		return UploadMetadata{}, nil
	}
	if s.committing[target] != nil || s.committing[stage] != nil {
		return UploadMetadata{}, nil
	}
	return m, s.reserveLocked(target, stage)
}

func (s *UploadService) discardTerminalStage(ctx context.Context, target, stage string) bool {
	store, ok := s.publications.(storage.UnpublishedStageStore)
	if !ok || target == "" {
		return false
	}
	m, release := s.claimTerminalStage(target, stage)
	if release == nil {
		return false
	}
	defer release()
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		// Retry and restore always publish a quarantined generation under its
		// operation key. Even an unconfirmed intent requires reconciliation.
		raw, err := j.Read(receiptKey("", m.OperationID))
		if err != nil {
			return err
		}
		if raw != nil {
			return ErrPublicationUncertain
		}
		s.policyGate.RLock()
		defer s.policyGate.RUnlock()
		if s.retirementBlocked(m, time.Now().UTC()) {
			return errReceiptMismatch
		}
		return store.DiscardUnpublished(ctx, storage.PublicationIdentity{Stage: stage, Destination: target, Operation: m.OperationID, Digest: m.Checksum, Size: m.Size})
	})
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.metadata, target)
	s.updateOperationalMetricsLocked()
	return true
}
