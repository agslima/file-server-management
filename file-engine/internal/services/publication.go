package services

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// ConfigurePublicationRecovery is called once by the composition root.
// Adapters without conditional retirement retain the pending-only contract.
func (s *UploadService) ConfigurePublicationRecovery() {
	s.publications, _ = s.st.(storage.PublicationStore)
}

type (
	publicationActorKey   struct{}
	publicationSessionKey struct{}
)

func WithPublicationActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, publicationActorKey{}, actor)
}

type publicationReceipt struct {
	AwaitingWrite                                 bool
	Resolution, ResolvedBy, ResolutionCorrelation string
	ResolvedAt                                    time.Time
	Key                                           string
	Meta                                          UploadMetadata
	Actor, Session, LastActor                     string
	PreparedAt, PublishedAt, RetiredAt            time.Time
	Attempts                                      int
	NextAttempt                                   time.Time
}

var (
	ErrPublicationClosed    = errors.New("publication closed without a write")
	ErrPublicationUncertain = errors.New("publication requires reconciliation; do not republish")
	errReceiptMismatch      = errors.New("publication identity mismatch")
)

func receiptKey(key, operation string) string {
	if key != "" {
		return fmt.Sprintf("%x", sha256.Sum256([]byte("key:"+key)))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("operation:"+operation)))
}

func readReceipt(j storage.Receipts, key string) (*publicationReceipt, error) {
	raw, err := j.Read(key)
	if err != nil || raw == nil {
		return nil, err
	}
	var r publicationReceipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode publication: %w", err)
	}
	m := r.Meta
	if !r.validResolution() || r.Key != key || r.Attempts < 0 || r.Attempts > retirementLimit || m.CleanupPending != r.RetiredAt.IsZero() {
		return nil, errReceiptMismatch
	}
	if r.Actor == "" || r.PreparedAt.IsZero() || m.OperationID == "" || m.TenantID == "" || tenantFromPath(m.Path) != m.TenantID ||
		path.Dir(m.StagePath) != "/quarantine/"+m.TenantID || !strings.HasPrefix(path.Base(m.StagePath), m.OperationID+"-") {
		return nil, errReceiptMismatch
	}
	return &r, nil
}

func (r *publicationReceipt) save(j storage.Receipts, key string) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return j.Replace(key, raw)
}

func (s *UploadService) preparePublication(ctx context.Context, keys uploadKeys, r *publicationReceipt) error {
	// An intent prevents a second publisher even while the volume journal is unlocked.
	return s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		prior, err := keys.lookup(j, r.Meta.TenantID, r.Actor)
		if err != nil {
			return err
		}
		if prior != nil {
			return ErrPublicationUncertain
		}
		// Persist the hint first. A crash can leave a dangling hint, which
		// never authorizes replay without a matching receipt.
		if keys.index != "" {
			if err := j.IndexSession(keys.index, r.Key); err != nil {
				return err
			}
		}
		return r.save(j, r.Key)
	})
}

func (s *UploadService) publishRecorded(ctx context.Context, m *UploadMetadata, body io.Reader, requestKey string) error {
	actor, _ := ctx.Value(publicationActorKey{}).(string)
	session, _ := ctx.Value(publicationSessionKey{}).(string)
	if actor == "" {
		return errReceiptMismatch
	}
	keys := requestKeys(ctx, m.Path, requestKey)
	if requestKey == "" {
		keys.current = receiptKey("", m.OperationID)
	}
	key := keys.current
	r := publicationReceipt{AwaitingWrite: true, Key: key, Meta: *m, Actor: actor, LastActor: actor, Session: session, PreparedAt: time.Now().UTC()}
	r.Meta.CleanupPending = true
	if err := s.preparePublication(ctx, keys, &r); err != nil {
		return fmt.Errorf("persist publication intent: %w", err)
	}
	if err := s.claimPublicationWrite(ctx, &r); err != nil {
		return fmt.Errorf("%w: %w", ErrPublicationUncertain, err)
	}
	if err := s.publications.WriteGeneration(ctx, m.Path, body, "head:"+m.OperationID); err != nil {
		return fmt.Errorf("%w: %w", ErrPublicationUncertain, err)
	}
	// Do not report a committed write as retryable if the request was canceled.
	m.CleanupPending = true
	evidence, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.policy.RequestTimeout)
	defer cancel()
	err := s.publications.WithReceipts(evidence, func(j storage.Receipts) error {
		saved, err := readReceipt(j, key)
		if err != nil {
			return err
		}
		if saved == nil || *saved != r {
			return errReceiptMismatch
		}
		r.PublishedAt = time.Now().UTC()
		if err := r.save(j, key); err != nil {
			return err
		}
		s.attemptRetirement(ctx, j, key, &r)
		m.CleanupPending = r.Meta.CleanupPending
		return nil
	})
	if err != nil {
		s.warnRetirement(&r, err)
	}
	return nil
}

const retirementLimit = 5

func (s *UploadService) warnRetirement(r *publicationReceipt, err error) {
	if s.log != nil {
		s.log.Warnf("upload retirement pending operation_id=%s attempts=%d exhausted=%t error=%v", r.Meta.OperationID, r.Attempts, r.Attempts >= retirementLimit, err)
	}
}

// Caller holds the receipt lock. Policy writers cannot change eligibility
// between the check and the conditional unlink.
func (s *UploadService) retirementBlocked(m UploadMetadata, now time.Time) bool {
	p := s.tenantGovernancePolicy(m.TenantID)
	return s.driftDetected || m.LegalHold || p.LegalHold || s.pathUnderLegalHold(m.Path) || now.Before(m.RetainUntil) || now.Before(m.CreatedAt.Add(time.Duration(p.RetentionSeconds)*time.Second))
}

// Persist the attempt before unlink so a crash cannot reset the retry budget.
func (s *UploadService) attemptRetirement(ctx context.Context, j storage.Receipts, key string, r *publicationReceipt) {
	now := time.Now().UTC()
	if !r.RetiredAt.IsZero() || (r.PublishedAt.IsZero() && r.Resolution != ClosedUnpublished) || now.Before(r.NextAttempt) || r.Attempts >= retirementLimit {
		return
	}
	m := r.Meta
	s.policyGate.RLock()
	defer s.policyGate.RUnlock()
	if s.retirementBlocked(m, now) {
		return
	}
	r.Attempts++
	r.NextAttempt = now.Add(time.Second << (r.Attempts - 1))
	if err := r.save(j, key); err != nil {
		s.warnRetirement(r, err)
		return
	}
	err := s.retireReceiptStage(ctx, r)
	if err != nil {
		s.warnRetirement(r, err)
		return
	}
	completed := *r
	completed.RetiredAt = time.Now().UTC()
	completed.Meta.CleanupPending = false
	if err := completed.save(j, key); err != nil {
		s.warnRetirement(r, err)
		return
	}
	*r = completed
}

// Resolve only the target for authorization. Replay checks actor and session
// again under ownership before returning metadata or attempting removal.
func (s *UploadService) recordedPath(ctx context.Context, session, key string) (string, error) {
	if s.publications == nil || key == "" {
		return "", errors.New("resumable session not found")
	}
	actor := publicationActor(ctx)
	var target string
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		name, err := j.SessionReceipt(scopedKey("session", session, actor, key))
		if err != nil {
			return err
		}
		legacy := name == ""
		if legacy {
			name = receiptKey(key, "")
		}
		r, err := readReceipt(j, name)
		if err != nil {
			return err
		}
		if r == nil || r.Session != session || r.Actor != actor || actor == "" {
			return errReceiptMismatch
		}
		if !legacy && name != scopedKey("publish", r.Meta.TenantID, actor, key) {
			return errReceiptMismatch
		}
		target = r.Meta.Path
		return nil
	})
	return target, err
}

// Cleanup may legitimately defer work (hold, backoff or exhausted attempts).
// Do not return an operator decision through a replay or retirement response
// until that exact record has been persisted under the receipt lock.
func (s *UploadService) retryRecordedRetirement(ctx context.Context, j storage.Receipts, r *publicationReceipt, actor string) error {
	if r.Resolution != "" {
		if err := r.save(j, r.Key); err != nil {
			return err
		}
	}
	r.LastActor = actor
	s.attemptRetirement(ctx, j, r.Key, r)
	return nil
}

func (s *UploadService) replayRecorded(ctx context.Context, target string, keys uploadKeys) (UploadMetadata, bool, error) {
	if s.publications == nil || keys.current == "" {
		return UploadMetadata{}, false, nil
	}
	actor := publicationActor(ctx)
	var meta UploadMetadata
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		r, err := keys.lookup(j, tenantFromPath(target), actor)
		if err != nil || r == nil {
			return err
		}
		if r.Actor != actor || r.Session != keys.session || target != r.Meta.Path {
			return errReceiptMismatch
		}
		if r.Resolution == ClosedUnpublished {
			return ErrPublicationClosed
		}
		if r.PublishedAt.IsZero() {
			return ErrPublicationUncertain
		}
		if err := s.retryRecordedRetirement(ctx, j, r, actor); err != nil {
			return err
		}
		meta = r.Meta
		meta.Replayed = true
		s.refreshRetirement(meta)
		return nil
	})
	return meta, err != nil || meta.Replayed, err
}

func (s *UploadService) refreshRetirement(m UploadMetadata) {
	if m.CleanupPending {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.metadata[m.Path]; ok && current.OperationID == m.OperationID {
		current.CleanupPending = false
		s.metadata[m.Path] = current
	}
	for id, entry := range s.dlq {
		if entry.PendingCleanupID == m.OperationID {
			entry.PendingCleanupID = ""
			s.dlq[id] = entry
		}
	}
}

// RetirementBacklog includes uncertain intents. Age and counts never grant deletion.
type RetirementBacklog struct {
	Count         int   `json:"count"`
	Bytes         int64 `json:"bytes"`
	OldestSeconds int64 `json:"oldest_seconds"`
	Exhausted     int   `json:"exhausted"`
	Uncertain     int   `json:"uncertain"`
}

func (s *UploadService) RetirementBacklog(ctx context.Context) (RetirementBacklog, error) {
	var b RetirementBacklog
	if s.publications == nil {
		return b, errors.New("publication journal unavailable")
	}
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		return visitReceipts(ctx, j, func(_ string, r *publicationReceipt) error {
			if !r.RetiredAt.IsZero() {
				return nil
			}
			b.Count++
			b.Bytes += r.Meta.Size
			b.OldestSeconds = max(b.OldestSeconds, int64(time.Since(r.PreparedAt).Seconds()))
			if r.Attempts >= retirementLimit {
				b.Exhausted++
			}
			if r.PublishedAt.IsZero() && r.Resolution != ClosedUnpublished {
				b.Uncertain++
			}
			return nil
		})
	})
	return b, err
}

func visitReceipts(ctx context.Context, j storage.Receipts, fn func(string, *publicationReceipt) error) error {
	keys, err := j.Keys()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := readReceipt(j, key)
		if err != nil {
			return err
		}
		if r != nil {
			if err := fn(key, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// RetryRetirement requires prior administrator, tenant and path authorization.
// It cannot publish, rescan or take over an ambiguous operation.
func (s *UploadService) RetryRetirement(ctx context.Context, actor, target, operation string) (UploadMetadata, error) {
	if s.publications == nil || actor == "" || operation == "" {
		return UploadMetadata{}, errReceiptMismatch
	}
	var meta UploadMetadata
	err := s.publications.WithReceipts(ctx, func(j storage.Receipts) error {
		return visitReceipts(ctx, j, func(_ string, r *publicationReceipt) error {
			if r.Meta.Path != target || r.Meta.OperationID != operation {
				return nil
			}
			if r.PublishedAt.IsZero() {
				return ErrPublicationUncertain
			}
			if err := s.retryRecordedRetirement(ctx, j, r, actor); err != nil {
				return err
			}
			meta = r.Meta
			s.refreshRetirement(meta)
			return nil
		})
	})
	if err == nil && meta.OperationID == "" {
		err = errReceiptMismatch
	}
	return meta, err
}

// Generated stages must never reach the generic age-only delete path.
func managedStage(name string) bool {
	return strings.HasPrefix(name, quarantinePrefix+"/") && strings.HasPrefix(path.Base(name), "upl_")
}
