package services

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/security"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const (
	stagePending   = "pending"
	stageInfected  = "infected"
	stageResolved  = "resolved"
	stageAbandoned = "abandoned"
)

// The stage inode owns this record. The publication journal takes precedence
// from intent onward. A record alone never authorizes a scan or publication.
type stageOwner struct {
	Meta            UploadMetadata
	PolicyHash      string
	PublicationKey  string
	State           string
	ResolvedBy      string
	ResolvedAt      time.Time
	CleanupAttempts int
	RecentAttempts  []time.Time
}

type ownedStage struct {
	stageOwner
	lease storage.StageLease
}

func (s *UploadService) newStageOwner(m UploadMetadata, key string) stageOwner {
	s.mu.RLock()
	defer s.mu.RUnlock()
	policy := s.tenantGovernancePolicy(m.TenantID)
	m.CreatedAt = time.Now().UTC()
	m.RetainUntil = m.CreatedAt.Add(time.Duration(policy.RetentionSeconds) * time.Second)
	m.LegalHold = policy.LegalHold || s.pathUnderLegalHold(m.Path)
	return stageOwner{Meta: m, PolicyHash: s.stagePolicyHash(m), PublicationKey: key, State: stagePending}
}

func (o *ownedStage) release() {
	if o != nil && o.lease != nil {
		_ = o.lease.Close()
	}
}

func (o *ownedStage) persist() error {
	raw, err := json.Marshal(o.stageOwner)
	if err != nil {
		return err
	}
	return o.lease.SaveOwner(raw)
}

func (o *ownedStage) quarantine(m UploadMetadata, infected bool) error {
	if o.lease == nil {
		return nil
	}
	m.LegalHold = m.LegalHold || o.Meta.LegalHold
	if m.RetainUntil.Before(o.Meta.RetainUntil) {
		m.RetainUntil = o.Meta.RetainUntil
	}
	o.Meta = m
	if infected {
		o.State = stageInfected
	}
	return o.persist()
}

func (o stageOwner) valid(stage string) bool {
	m := o.Meta
	normalized, err := security.NormalizeTenantPath(m.Path)
	if err != nil || normalized != m.Path || m.TenantID == "" || tenantFromPath(normalized) != m.TenantID || m.StagePath != stage {
		return false
	}
	if !validStageOperation(m.OperationID) || m.CreatedAt.IsZero() || m.RetainUntil.Before(m.CreatedAt) || m.Size < 0 || o.PolicyHash == "" {
		return false
	}
	if digest, err := hex.DecodeString(m.Checksum); err != nil || len(digest) != 32 {
		return false
	}
	expected := path.Join(quarantinePrefix, m.TenantID, m.OperationID+"-"+strings.TrimSpace(path.Base(m.Path)))
	if stage != expected || m.CleanupPending || o.CleanupAttempts < len(o.RecentAttempts) || len(o.RecentAttempts) > retirementLimit {
		return false
	}
	switch o.State {
	case stagePending:
		return o.CleanupAttempts == 0
	case stageInfected:
		return m.ScanStatus == ports.MalwareStatusQuarantined
	case stageResolved, stageAbandoned:
		return o.ResolvedBy != "" && !o.ResolvedAt.IsZero()
	default:
		return false
	}
}

func (s *UploadService) claimStage(ctx context.Context, stage string) (*ownedStage, error) {
	store, ok := s.publications.(storage.StageOwnerStore)
	if !ok {
		return nil, errors.New("stage ownership unavailable")
	}
	lease, raw, err := store.ClaimStage(ctx, stage)
	if err != nil {
		return nil, err
	}
	o := &ownedStage{lease: lease}
	if err := json.Unmarshal(raw, &o.stageOwner); err != nil || !o.valid(stage) {
		o.release()
		return nil, errReceiptMismatch
	}
	return o, nil
}

func (s *UploadService) pinRescan(ctx context.Context, m UploadMetadata) (*ownedStage, error) {
	if s.publications == nil {
		return nil, nil
	}
	o, err := s.claimStage(ctx, m.StagePath)
	if err != nil {
		return nil, fmt.Errorf("claim stage for scan: %w", err)
	}
	saved := o.Meta
	if saved.OperationID != m.OperationID || saved.Path != m.Path || saved.Checksum != m.Checksum || saved.Size != m.Size || o.State == stageAbandoned {
		o.release()
		return nil, errReceiptMismatch
	}
	return o, nil
}

func (o *ownedStage) checkUnpublished(j storage.Receipts) error {
	// Restores and retries publish under the operation key. Initial direct
	// and resumable writes can instead use a scoped client-key digest.
	for _, key := range []string{receiptKey("", o.Meta.OperationID), o.PublicationKey} {
		if key == "" {
			continue
		}
		r, err := readReceipt(j, key)
		if err != nil {
			return err
		}
		if r != nil && r.Meta.OperationID == o.Meta.OperationID {
			return ErrPublicationUncertain
		}
	}
	return nil
}

func (o *ownedStage) identity() storage.PublicationIdentity {
	m := o.Meta
	return storage.PublicationIdentity{Stage: m.StagePath, Destination: m.Path, Operation: m.OperationID, Digest: m.Checksum, Size: m.Size}
}

func (o *ownedStage) resolve(actor, state string) error {
	if actor == "" {
		return errReceiptMismatch
	}
	if o.State == state {
		// A failed inode sync can leave a visible xattr. Rewrite and sync
		// the same decision under the lease without reassigning it.
		return o.persist()
	}
	if o.State != stagePending {
		return errReceiptMismatch
	}
	o.State = state
	o.ResolvedBy = actor
	o.ResolvedAt = time.Now().UTC()
	return o.persist()
}

func (s *UploadService) resolveDLQStage(ctx context.Context, actor string, entry ScanDLQEntry) error {
	if actor == "" {
		return errReceiptMismatch
	}
	owner, err := s.claimStage(ctx, entry.StagePath)
	if err != nil {
		return err
	}
	defer owner.release()
	if owner.Meta.Path != entry.Path {
		return errReceiptMismatch
	}
	return s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		if err := owner.checkUnpublished(j); err != nil {
			return err
		}
		return owner.lease.WithUnpublishedStage(ctx, owner.identity(), func() error {
			if owner.State == stageAbandoned {
				// A peer may have abandoned this exact stage. Preserve its
				// decision and re-establish durability before closing the DLQ.
				return owner.resolve(actor, stageAbandoned)
			}
			return owner.resolve(actor, stageResolved)
		})
	})
}

// StageSummary contains only evidence for the authorized destination. Busy,
// unowned and journal-managed stages are never offered as cleanup candidates.
type StageSummary struct {
	Operation       string      `json:"operation_id"`
	State           string      `json:"state"`
	Size            int64       `json:"size"`
	Digest          string      `json:"checksum"`
	CreatedAt       time.Time   `json:"created_at"`
	CleanupAttempts int         `json:"cleanup_attempts"`
	RecentAttempts  []time.Time `json:"recent_attempts,omitempty"`
}

func (s *UploadService) InspectStages(ctx context.Context, target string) ([]StageSummary, error) {
	tenant := tenantFromPath(target)
	if tenant == "" || s.publications == nil {
		return nil, errReceiptMismatch
	}
	items, err := s.st.List(ctx, path.Join(quarantinePrefix, tenant))
	if errors.Is(err, os.ErrNotExist) {
		return []StageSummary{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []StageSummary{}
	for _, obj := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if obj.IsDir || !managedStage(obj.Path) {
			continue
		}
		o, err := s.claimStage(ctx, obj.Path)
		if err != nil {
			continue
		}
		if o.Meta.Path == target {
			err = s.publications.WithReceipts(ctx, o.checkUnpublished)
			if err == nil {
				out = append(out, StageSummary{Operation: o.Meta.OperationID, State: o.State, Size: o.Meta.Size, Digest: o.Meta.Checksum, CreatedAt: o.Meta.CreatedAt, CleanupAttempts: o.CleanupAttempts, RecentAttempts: o.RecentAttempts})
			}
		}
		o.release()
		if err != nil && !errors.Is(err, ErrPublicationUncertain) {
			return nil, err
		}
	}
	return out, ctx.Err()
}

// AbandonStage never deletes bytes or changes a publication receipt.
func (s *UploadService) AbandonStage(ctx context.Context, req ReconciliationRequest) error {
	var meta UploadMetadata
	err := s.withOwnedStage(ctx, req, func(o *ownedStage) error {
		meta = o.Meta
		return o.resolve(req.Actor, stageAbandoned)
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishStageDLQLocked(meta)
	s.updateOperationalMetricsLocked()
	return nil
}

// RebindStagePolicy requires the same authorization as abandonment. Only
// terminal stages are eligible. Neither hold nor retry history is reset.
func (s *UploadService) RebindStagePolicy(ctx context.Context, req ReconciliationRequest) error {
	return s.withOwnedStage(ctx, req, func(o *ownedStage) error {
		if o.State == stagePending || s.retirementBlocked(o.Meta, time.Now().UTC()) {
			return errReceiptMismatch
		}
		o.PolicyHash = s.stagePolicyHash(o.Meta)
		return o.persist()
	})
}

func (s *UploadService) withOwnedStage(ctx context.Context, req ReconciliationRequest, apply func(*ownedStage) error) error {
	if s.publications == nil || req.Actor == "" || !validStageOperation(req.Operation) {
		return errReceiptMismatch
	}
	stage := path.Join(quarantinePrefix, tenantFromPath(req.Target), req.Operation+"-"+strings.TrimSpace(path.Base(req.Target)))
	o, err := s.claimStage(ctx, stage)
	if err != nil {
		return err
	}
	defer o.release()
	if o.Meta.Path != req.Target || o.Meta.OperationID != req.Operation {
		return errReceiptMismatch
	}
	return s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		if err := o.checkUnpublished(j); err != nil {
			return err
		}
		s.policyGate.RLock()
		defer s.policyGate.RUnlock()
		return o.lease.WithUnpublishedStage(ctx, o.identity(), func() error {
			return apply(o)
		})
	})
}

func validStageOperation(operation string) bool {
	suffix, ok := strings.CutPrefix(operation, "upl_")
	if !ok || len(suffix) != 32 {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}
