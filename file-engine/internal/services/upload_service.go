package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/security"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const quarantinePrefix = "/quarantine"

type UploadPolicy struct {
	StageLimits        storage.StageLimits
	MaxObjectSizeBytes int64
	TenantQuotaBytes   int64
	TenantObjectLimit  int64
	RequestTimeout     time.Duration
	RequireCleanScan   bool
	ScanRetryAttempts  int
	ScanRetryBackoff   time.Duration
}

const PublishedCleanupPending = "published_cleanup_pending"

type UploadMetadata struct {
	OperationID    string
	CleanupPending bool
	Replayed       bool `json:"-"`
	TenantID       string
	Path           string
	StagePath      string
	Size           int64
	Checksum       string
	ScanStatus     ports.MalwareScanStatus
	ScannedBy      string
	StorageClass   string
	CreatedAt      time.Time
	RetainUntil    time.Time
	LegalHold      bool
	ArchivedAt     time.Time
}

type ScanDLQEntry struct {
	PendingCleanupID string    `json:"pending_cleanup_id,omitempty"`
	ID               string    `json:"id"`
	Path             string    `json:"path"`
	StagePath        string    `json:"stage_path"`
	Reason           string    `json:"reason"`
	Attempts         int       `json:"attempts"`
	LastError        string    `json:"last_error,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	ResolvedAt       time.Time `json:"resolved_at,omitempty"`
	Resolved         bool      `json:"resolved"`
}

type CleanupReport struct {
	Deleted int `json:"deleted"`
	Skipped int `json:"skipped"`
}

type IntegrityFailure struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type IntegrityReport struct {
	Checked  int                `json:"checked"`
	Failed   int                `json:"failed"`
	Failures []IntegrityFailure `json:"failures"`
}

type UploadService struct {
	buffers      map[string]bufferUsage
	bufferTotal  bufferUsage
	publications storage.PublicationStore
	st           storage.Storage
	scanner      ports.MalwareScanner
	policy       UploadPolicy
	governance   GovernancePolicy
	log          *logger.Logger

	// Policy writers take policyGate before mu. Retirement keeps policy
	// stable without holding the metadata lock during storage operations.
	policyGate       sync.RWMutex
	mu               sync.RWMutex
	committing       map[string]chan struct{}
	metadata         map[string]UploadMetadata
	idempotency      map[string]idempotencyRecord
	initIdempotency  map[string]initIdempotencyRecord
	dlq              map[string]ScanDLQEntry
	dlqSeq           int64
	sweepScheduled   bool
	resumable        map[string]*resumableUpload
	rateByTenant     map[string]tenantRateWindow
	governanceEvents []GovernanceEvent
	sourcePolicy     GovernancePolicy
	sourceVersion    string
	driftDetected    bool
	lastDriftCheck   time.Time
}

type resumableUpload struct {
	InitKey    string
	RetryKey   string
	Sealed     bool
	Finalizing bool
	ExpiresAt  time.Time
	Actor      string
	TargetPath string
	Buffer     bytes.Buffer
	Offset     int64
}

type idempotencyRecord struct {
	Session    string
	Path       string
	Meta       UploadMetadata
	ErrMessage string
}

type initIdempotencyRecord struct {
	Path      string
	SessionID string
}

type tenantRateWindow struct {
	WindowStart time.Time
	Count       int64
}

func NewUploadService(st storage.Storage, scanner ports.MalwareScanner, policy UploadPolicy) *UploadService {
	return NewUploadServiceWithLogger(st, scanner, policy, nil)
}

func NewUploadServiceWithLogger(st storage.Storage, scanner ports.MalwareScanner, policy UploadPolicy, logg *logger.Logger) *UploadService {
	if policy.RequestTimeout <= 0 {
		policy.RequestTimeout = 10 * time.Second
	}
	if policy.ScanRetryAttempts <= 0 {
		policy.ScanRetryAttempts = 3
	}
	if policy.ScanRetryBackoff <= 0 {
		policy.ScanRetryBackoff = 200 * time.Millisecond
	}
	if policy.StageLimits == (storage.StageLimits{}) {
		policy.StageLimits = storage.DefaultStageLimits()
	}
	return &UploadService{
		buffers: make(map[string]bufferUsage),
		st:      st, scanner: scanner, policy: policy, log: logg,
		committing: make(map[string]chan struct{}),
		metadata:   map[string]UploadMetadata{}, idempotency: map[string]idempotencyRecord{}, initIdempotency: map[string]initIdempotencyRecord{}, dlq: map[string]ScanDLQEntry{}, resumable: map[string]*resumableUpload{},
		rateByTenant: map[string]tenantRateWindow{},
		governance: GovernancePolicy{
			Default: TenantGovernancePolicy{QuotaBytes: policy.TenantQuotaBytes, ObjectLimit: policy.TenantObjectLimit},
			Tenants: map[string]TenantGovernancePolicy{},
		},
	}
}

func (s *UploadService) StartResumableUpload(targetPath, idempotencyKey string) (string, error) {
	return s.StartResumableUploadForActor(targetPath, idempotencyKey, "")
}

func (s *UploadService) StartResumableUploadForActor(targetPath, idempotencyKey, actor string) (string, error) {
	normalized, err := security.NormalizeTenantPath(targetPath)
	if err != nil {
		return "", err
	}
	idempotencyKey = scopedKey("init", tenantFromPath(normalized), actor, idempotencyKey)
	s.mu.Lock()
	defer s.mu.Unlock()
	if idempotencyKey != "" {
		if existing, ok := s.initIdempotency[idempotencyKey]; ok && !s.expireSessionLocked(existing.SessionID, time.Now()) {
			if existing.Path != normalized {
				return "", errors.New("idempotency key already used for a different target path")
			}
			return existing.SessionID, nil
		}
	}
	id, err := newResumableSessionID()
	if err != nil {
		return "", err
	}
	for {
		if _, exists := s.resumable[id]; !exists {
			break
		}
		id, err = newResumableSessionID()
		if err != nil {
			return "", err
		}
	}
	if err := s.reserveBufferLocked(tenantFromPath(normalized), 0, 1, time.Now()); err != nil {
		return "", err
	}
	s.resumable[id] = &resumableUpload{TargetPath: normalized, Actor: actor, InitKey: idempotencyKey, ExpiresAt: time.Now().Add(sessionIdleLimit)}
	s.scheduleSessionSweepLocked()
	if idempotencyKey != "" {
		s.initIdempotency[idempotencyKey] = initIdempotencyRecord{Path: normalized, SessionID: id}
	}
	return id, nil
}

func newResumableSessionID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate resumable session id: %w", err)
	}
	return "upl_" + hex.EncodeToString(b), nil
}

func (s *UploadService) ResolveResumablePath(ctx context.Context, sessionID, idempotencyKey string) (string, error) {
	s.mu.Lock()
	s.expireSessionLocked(sessionID, time.Now())
	session, active := s.resumable[sessionID]
	existing, cached := s.idempotency[scopedKey("session", sessionID, publicationActor(ctx), idempotencyKey)]
	if active {
		defer s.mu.Unlock()
		if (session.Actor != "" || session.Sealed) && session.Actor != publicationActor(ctx) {
			return "", errReceiptMismatch
		}
		return session.TargetPath, nil
	}
	s.mu.Unlock()
	if idempotencyKey != "" && cached {
		return existing.Path, nil
	}
	return s.recordedPath(ctx, sessionID, idempotencyKey)
}

func (s *UploadService) UploadChunk(sessionID string, offset int64, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Admission and any pressure sweep must use the same expiry boundary.
	now := time.Now()
	s.expireSessionLocked(sessionID, now)
	r, ok := s.resumable[sessionID]
	if !ok {
		return errors.New("resumable session not found")
	}
	if r.Sealed {
		return ErrSessionSealed
	}
	if offset != r.Offset {
		return errors.New("invalid chunk offset")
	}
	size := int64(len(data))
	if limit := s.policy.MaxObjectSizeBytes; limit > 0 && size > limit-r.Offset {
		return errors.New("max object size exceeded")
	}
	if err := s.reserveBufferLocked(tenantFromPath(r.TargetPath), size, 0, now); err != nil {
		return err
	}
	n, err := r.Buffer.Write(data)
	r.Offset += int64(n)
	if n > 0 {
		r.ExpiresAt = time.Now().Add(sessionIdleLimit)
	}
	return err
}

func (s *UploadService) FinalizeResumableUpload(ctx context.Context, sessionID, idempotencyKey string) (UploadMetadata, error) {
	ctx = context.WithValue(ctx, publicationSessionKey{}, sessionID)
	s.mu.Lock()
	s.expireSessionLocked(sessionID, time.Now())
	r, ok := s.resumable[sessionID]
	if !ok {
		s.mu.Unlock()
		target, err := s.ResolveResumablePath(ctx, sessionID, idempotencyKey)
		if err != nil {
			return UploadMetadata{}, err
		}
		keys := requestKeys(ctx, target, idempotencyKey)
		if meta, found, err := s.replayRecorded(ctx, target, keys); found {
			return meta, err
		}
		if meta, found, err := s.replayUpload(target, keys); found {
			return meta, err
		}
		return UploadMetadata{}, errReceiptMismatch
	}
	if (r.Actor != "" || r.Sealed) && r.Actor != publicationActor(ctx) {
		s.mu.Unlock()
		return UploadMetadata{}, errReceiptMismatch
	}
	key := scopedKey("session", sessionID, publicationActor(ctx), idempotencyKey)
	if r.Finalizing || (r.Sealed && r.RetryKey != key) {
		s.mu.Unlock()
		return UploadMetadata{}, ErrSessionSealed
	}
	if !r.Sealed {
		r.Sealed = true
		r.Actor = publicationActor(ctx)
		r.RetryKey = key
		r.ExpiresAt = time.Now().Add(sessionIdleLimit)
	}
	r.Finalizing = true
	s.mu.Unlock()

	meta, err := s.UploadStream(ctx, r.TargetPath, bytes.NewReader(r.Buffer.Bytes()), idempotencyKey)
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Finalizing = false
	if !IsAdmissionThrottle(err) {
		s.removeSessionLocked(sessionID, r)
	} else if s.expireSessionLocked(sessionID, time.Now()) {
		return UploadMetadata{}, errors.New("resumable session not found")
	}
	return meta, err
}

func (s *UploadService) SetGovernancePolicy(p GovernancePolicy) error {
	if err := p.Validate(); err != nil {
		return err
	}
	s.policyGate.Lock()
	defer s.policyGate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Tenants == nil {
		p.Tenants = map[string]TenantGovernancePolicy{}
	}
	s.governance = p
	return nil
}

func (s *UploadService) UpdateGovernancePolicy(actorID string, p GovernancePolicy) (string, string, error) {
	if err := p.Validate(); err != nil {
		return "", "", err
	}
	s.policyGate.Lock()
	defer s.policyGate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Tenants == nil {
		p.Tenants = map[string]TenantGovernancePolicy{}
	}
	beforeHash := governancePolicyHash(s.governance)
	afterHash := governancePolicyHash(p)
	s.governance = p
	s.appendGovernanceEventLocked(actorID, "control-plane", "policy_update", "/governance/policy", "allow", fmt.Sprintf("before_hash=%s after_hash=%s", beforeHash, afterHash))
	return beforeHash, afterHash, nil
}

func governancePolicyHash(p GovernancePolicy) string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *UploadService) GovernanceEvents() []GovernanceEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]GovernanceEvent, len(s.governanceEvents))
	copy(out, s.governanceEvents)
	return out
}

type EffectiveGovernancePolicy struct {
	TenantID      string                 `json:"tenant_id"`
	TenantPolicy  TenantGovernancePolicy `json:"tenant_policy"`
	Lifecycle     LifecyclePolicy        `json:"lifecycle"`
	PathHolds     []string               `json:"path_holds"`
	SourceVersion string                 `json:"source_version,omitempty"`
	DriftDetected bool                   `json:"drift_detected"`
	LastDriftAt   time.Time              `json:"last_drift_check_at,omitempty"`
}

func (s *UploadService) EffectivePolicy(tenantID string) EffectiveGovernancePolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return EffectiveGovernancePolicy{
		TenantID:      tenantID,
		TenantPolicy:  s.tenantGovernancePolicy(tenantID),
		Lifecycle:     s.governance.Lifecycle,
		PathHolds:     append([]string(nil), s.governance.PathHolds...),
		SourceVersion: s.sourceVersion,
		DriftDetected: s.driftDetected,
		LastDriftAt:   s.lastDriftCheck,
	}
}

func (s *UploadService) SetGovernanceSource(p GovernancePolicy, version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sourcePolicy = p
	s.sourceVersion = version
}

func (s *UploadService) CheckGovernanceDrift(actorID string) bool {
	s.policyGate.Lock()
	defer s.policyGate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastDriftCheck = time.Now().UTC()
	drift := !reflect.DeepEqual(s.governance, s.sourcePolicy)
	reason := "in_sync"
	if drift {
		reason = "runtime_policy_mismatch"
	}
	s.driftDetected = drift
	s.appendGovernanceEventLocked(actorID, "control-plane", "policy_drift_check", "/governance/policy", "allow", reason)
	observability.DefaultMetrics.ObserveGovernanceDrift(drift, reason)
	return drift
}

func (s *UploadService) appendGovernanceEventLocked(actorID, tenantID, action, objectPath, decision, reason string) {
	s.governanceEvents = append(s.governanceEvents, GovernanceEvent{
		Timestamp: time.Now().UTC(),
		ActorID:   actorID,
		TenantID:  tenantID,
		Action:    action,
		Path:      objectPath,
		Decision:  decision,
		Reason:    reason,
	})
}

func (s *UploadService) enforceTenantRateLimitLocked(tenantID string, maxPerMinute int64) error {
	if maxPerMinute <= 0 {
		return nil
	}
	now := time.Now().UTC()
	window := s.rateByTenant[tenantID]
	if window.WindowStart.IsZero() || now.Sub(window.WindowStart) >= time.Minute {
		window = tenantRateWindow{WindowStart: now}
	}
	if window.Count >= maxPerMinute {
		return errTenantRate
	}
	window.Count++
	s.rateByTenant[tenantID] = window
	return nil
}

// beginCommit reserves all affected paths together, so moves cannot deadlock
// and unrelated objects can still make progress during storage I/O.
// Call after scanning, without holding mu, and release after updating metadata.
func (s *UploadService) beginCommit(ctx context.Context, paths ...string) (func(), error) {
	for {
		s.mu.Lock()
		if err := ctx.Err(); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		var pending chan struct{}
		for _, p := range paths {
			if pending = s.committing[p]; pending != nil {
				break
			}
		}
		if pending == nil {
			release := s.reserveLocked(paths...)
			s.mu.Unlock()
			return release, nil
		}
		s.mu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Caller holds mu and has verified every path is free.
func (s *UploadService) reserveLocked(paths ...string) func() {
	done := make(chan struct{})
	for _, p := range paths {
		s.committing[p] = done
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, p := range paths {
			delete(s.committing, p)
		}
		close(done)
	}
}

func (s *UploadService) Upload(ctx context.Context, targetPath string, content []byte) (UploadMetadata, error) {
	return s.UploadStream(ctx, targetPath, bytes.NewReader(content), "")
}

func (s *UploadService) UploadStream(ctx context.Context, targetPath string, content io.Reader, idempotencyKey string) (UploadMetadata, error) {
	normalized, err := security.NormalizeTenantPath(targetPath)
	if err != nil {
		return UploadMetadata{}, fmt.Errorf("normalize tenant path %q: %w", targetPath, err)
	}

	keys := requestKeys(ctx, normalized, idempotencyKey)
	if keys.current != "" {
		unlock, err := s.beginCommit(ctx, keys.current)
		if err != nil {
			return UploadMetadata{}, err
		}
		defer unlock()
		if meta, found, err := s.replayRecorded(ctx, normalized, keys); found {
			return meta, err
		}
	}
	if meta, found, err := s.replayUpload(normalized, keys); found {
		return meta, err
	}

	tenantID := tenantFromPath(normalized)
	if tenantID == "" {
		return UploadMetadata{}, errors.New("invalid tenant path")
	}
	policy := s.uploadPolicyForTenant(tenantID)
	if err := s.checkUploadLimits(tenantID, normalized, policy); err != nil {
		return UploadMetadata{}, admissionError(err)
	}

	tctx, cancel := context.WithTimeout(ctx, s.policy.RequestTimeout)
	defer cancel()
	stage, err := s.stageUpload(tctx, tenantID, normalized, content, policy.QuotaBytes, keys.current)
	if err != nil {
		return UploadMetadata{}, admissionError(err)
	}
	defer stage.release()
	meta := stage.Meta
	snapshot, snapshotErr := s.snapshotStagedContent(tctx, meta)
	if snapshot != nil {
		defer closeScanSnapshot(snapshot)
	}
	attempts, scanErr := s.scanStagedUpload(tctx, &meta, snapshot, snapshotErr)
	quarantine := snapshotErr != nil || (s.policy.RequireCleanScan && meta.ScanStatus != ports.MalwareStatusClean)
	commitCtx := tctx
	if quarantine {
		// A scan timeout must still record the quarantine and retry entry.
		commitCtx = ctx
	}
	release, err := s.beginCommit(commitCtx, normalized)
	if err != nil {
		return UploadMetadata{}, err
	}
	defer release()

	meta.CreatedAt = time.Now().UTC()
	meta.RetainUntil = meta.CreatedAt.Add(time.Duration(policy.RetentionSeconds) * time.Second)
	s.mu.RLock()
	meta.LegalHold = policy.LegalHold || s.pathUnderLegalHold(normalized)
	s.mu.RUnlock()
	if quarantine {
		infected := meta.ScanStatus == ports.MalwareStatusInfected
		meta.ScanStatus = ports.MalwareStatusQuarantined
		if err := stage.quarantine(meta, infected); err != nil {
			return meta, fmt.Errorf("persist quarantine ownership: %w", err)
		}
		return meta, s.recordQuarantine(meta, keys, attempts, scanErr)
	}
	if err := s.publishSnapshot(tctx, &meta, snapshot, idempotencyKey); err != nil {
		return UploadMetadata{}, err
	}
	s.storeMeta(meta, keys, "")
	return meta, nil
}

func (s *UploadService) replayUpload(normalized string, keys uploadKeys) (UploadMetadata, bool, error) {
	if keys.current == "" {
		return UploadMetadata{}, false, nil
	}
	s.mu.RLock()
	r, found := s.idempotency[keys.current]
	s.mu.RUnlock()
	if !found {
		return UploadMetadata{}, false, nil
	}
	if r.Session != keys.session {
		return UploadMetadata{}, true, errReceiptMismatch
	}
	if r.Path != normalized {
		return UploadMetadata{}, true, errors.New("idempotency key already used for a different target path")
	}
	if r.ErrMessage != "" {
		return r.Meta, true, errors.New(r.ErrMessage)
	}
	r.Meta.Replayed = true
	return r.Meta, true, nil
}

func (s *UploadService) uploadPolicyForTenant(tenantID string) TenantGovernancePolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tenantPolicy := s.tenantGovernancePolicy(tenantID)
	if tenantPolicy.QuotaBytes <= 0 {
		tenantPolicy.QuotaBytes = s.policy.TenantQuotaBytes
	}
	if tenantPolicy.ObjectLimit <= 0 {
		tenantPolicy.ObjectLimit = s.policy.TenantObjectLimit
	}
	return tenantPolicy
}

func (s *UploadService) checkUploadLimits(tenantID, normalized string, tenantPolicy TenantGovernancePolicy) error {
	s.mu.Lock()
	if err := s.enforceTenantRateLimitLocked(tenantID, tenantPolicy.RequestsPerMinute); err != nil {
		s.appendGovernanceEventLocked("system", tenantID, "upload", normalized, "deny", "rate_limit")
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	if tenantPolicy.QuotaBytes > 0 {
		used, objects := s.tenantUsage(tenantID)
		if tenantPolicy.ObjectLimit > 0 && objects >= tenantPolicy.ObjectLimit {
			s.mu.Lock()
			s.appendGovernanceEventLocked("system", tenantID, "upload", normalized, "deny", "object_limit")
			s.mu.Unlock()
			return errors.New("tenant object count limit exceeded")
		}
		if used >= tenantPolicy.QuotaBytes {
			s.mu.Lock()
			s.appendGovernanceEventLocked("system", tenantID, "upload", normalized, "deny", "quota_bytes")
			s.mu.Unlock()
			return errTenantQuota
		}
	}
	return nil
}

func (s *UploadService) stageUpload(ctx context.Context, tenantID, normalized string, content io.Reader, quotaBytes int64, key string) (*ownedStage, error) {
	stageID, err := newResumableSessionID()
	if err != nil {
		return nil, fmt.Errorf("generate staged object identity: %w", err)
	}
	stagePath := path.Join(quarantinePrefix, tenantID, stageID+"-"+strings.TrimSpace(path.Base(normalized)))
	h := sha256.New()
	cr := &countingReader{r: content}
	tr := io.TeeReader(cr, h)
	stage := &ownedStage{}
	describe := func() error {
		if err := s.checkStageSize(tenantID, normalized, quotaBytes, cr.n); err != nil {
			return err
		}
		stage.stageOwner = s.newStageOwner(UploadMetadata{
			OperationID: stageID, TenantID: tenantID, Path: normalized, StagePath: stagePath,
			Size: cr.n, Checksum: hex.EncodeToString(h.Sum(nil)), StorageClass: "standard",
			ScanStatus: ports.MalwareStatusUnknown,
		}, key)
		return nil
	}
	if s.publications != nil {
		store, ok := s.publications.(storage.StageOwnerStore)
		if !ok {
			return nil, errors.New("publication store lacks stage ownership")
		}
		stage.lease, err = store.WriteOwnedStage(ctx, stagePath, tr, stageID, func() ([]byte, error) {
			if err := describe(); err != nil {
				return nil, err
			}
			return json.Marshal(stage.stageOwner)
		})
	} else if err = s.st.AtomicWrite(ctx, stagePath, tr); err == nil {
		if err = describe(); err != nil {
			_ = s.st.Delete(ctx, stagePath)
		}
	}
	if err != nil {
		if errors.Is(err, storage.ErrStageCapacity) {
			observability.DefaultMetrics.IncRateLimitBlock("upload", "stage_capacity")
			return nil, storage.ErrStageCapacity
		}
		return nil, fmt.Errorf("write staged object %q: %w", stagePath, err)
	}
	return stage, nil
}

func (s *UploadService) checkStageSize(tenantID, normalized string, quotaBytes, size int64) error {
	if s.policy.MaxObjectSizeBytes > 0 && size > s.policy.MaxObjectSizeBytes {
		return errors.New("max object size exceeded")
	}
	if quotaBytes > 0 {
		used, _ := s.tenantUsage(tenantID)
		if used+size > quotaBytes {
			s.mu.Lock()
			s.appendGovernanceEventLocked("system", tenantID, "upload", normalized, "deny", "quota_bytes")
			s.mu.Unlock()
			return errTenantQuota
		}
	}

	return nil
}

func (s *UploadService) scanStagedUpload(ctx context.Context, meta *UploadMetadata, snapshot *os.File, snapshotErr error) (int, string) {
	if snapshotErr != nil {
		return 0, snapshotErr.Error()
	}
	if s.scanner == nil {
		return 0, ""
	}
	start := time.Now()
	result, attempts, err := s.scanWithRetry(ctx, *meta, snapshot)
	durationMs := time.Since(start).Milliseconds()
	level, message := "info", ""
	if err != nil {
		level, message = "warn", err.Error()
	} else {
		meta.ScanStatus, meta.ScannedBy = result.Status, result.Engine
	}
	observability.DefaultMetrics.ObserveMalwareScanDurationMs(durationMs)
	observability.DefaultMetrics.IncMalwareScanVerdict(string(meta.ScanStatus))
	if s.log != nil {
		fields := map[string]any{
			"path": meta.Path, "stage_path": meta.StagePath, "scan_duration_ms": durationMs,
			"scan_verdict": meta.ScanStatus, "scan_engine": meta.ScannedBy, "scan_attempts": attempts,
		}
		if err != nil {
			fields["scan_error"] = message
		}
		s.log.Event(level, "upload.scan.completed", fields)
	}
	return attempts, message
}

func (s *UploadService) recordQuarantine(meta UploadMetadata, keys uploadKeys, attempts int, scanErr string) error {
	const blocked = "malware scan gate blocked commit"
	s.mu.Lock()
	defer s.mu.Unlock()
	if scanErr != "" {
		s.enqueueScanDLQLocked(meta, "scanner_error", attempts, scanErr)
	}
	s.metadata[meta.Path] = meta
	s.cacheReplayLocked(keys, meta, blocked)
	s.updateOperationalMetricsLocked()
	return errors.New(blocked)
}

// snapshotStagedContent captures exactly the bytes identified by the original
// upload metadata into a private, size-bounded file. Neither scanner nor
// publication reopens the mutable quarantine key.
func (s *UploadService) snapshotStagedContent(ctx context.Context, meta UploadMetadata) (*os.File, error) {
	if meta.Size < 0 || meta.Checksum == "" || (s.policy.MaxObjectSizeBytes > 0 && meta.Size > s.policy.MaxObjectSizeBytes) {
		return nil, errors.New("invalid staged content identity")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := s.st.Open(ctx, meta.StagePath)
	if err != nil {
		return nil, fmt.Errorf("open staged content: %w", err)
	}
	defer func() { _ = source.Close() }()
	snapshot, err := os.CreateTemp("", "fsm-scan-*")
	if err != nil {
		return nil, fmt.Errorf("create scan snapshot: %w", err)
	}
	// Both consumers use this descriptor. Unlink before copying any bytes
	// so an interrupted scan cannot leave a named payload behind.
	if err := os.Remove(snapshot.Name()); err != nil {
		closeScanSnapshot(snapshot)
		return nil, fmt.Errorf("unlink private scan snapshot: %w", err)
	}
	h := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(snapshot, h), source, meta.Size); err != nil {
		closeScanSnapshot(snapshot)
		return nil, fmt.Errorf("read staged content: %w", err)
	}
	var extra [1]byte
	_, err = io.ReadFull(source, extra[:])
	if err != nil && !errors.Is(err, io.EOF) {
		closeScanSnapshot(snapshot)
		return nil, fmt.Errorf("check staged content length: %w", err)
	}
	if err == nil || hex.EncodeToString(h.Sum(nil)) != meta.Checksum {
		closeScanSnapshot(snapshot)
		return nil, errors.New("staged content identity mismatch")
	}
	if err := ctx.Err(); err != nil {
		closeScanSnapshot(snapshot)
		return nil, err
	}
	return snapshot, nil
}

func closeScanSnapshot(snapshot *os.File) {
	_ = snapshot.Close()
}

// publishSnapshot writes the same verified snapshot, never a second read of
// the quarantine path. After commit, never turn a retirement failure into a retryable write.
func (s *UploadService) publishSnapshot(ctx context.Context, meta *UploadMetadata, snapshot *os.File, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	body := io.NewSectionReader(snapshot, 0, meta.Size)
	if s.publications != nil {
		return s.publishRecorded(ctx, meta, body, key)
	}
	if err := s.st.AtomicWrite(ctx, meta.Path, body); err != nil {
		return fmt.Errorf("publish verified content: %w", err)
	}
	if err := s.retireStage(ctx, meta.StagePath); err != nil {
		meta.CleanupPending = true
		if s.log != nil {
			s.log.Warnf("published_cleanup_pending tenant_id=%s operation_id=%s bytes=%d: %v", meta.TenantID, meta.OperationID, meta.Size, err)
		}
	}
	return nil
}

func (s *UploadService) retireStage(ctx context.Context, stage string) error {
	if err := s.st.Delete(ctx, stage); err != nil {
		return fmt.Errorf("delete stage: %w", err)
	}
	exists, err := s.st.Exists(ctx, stage)
	if err != nil {
		return fmt.Errorf("verify stage retirement: %w", err)
	}
	if exists {
		return errors.New("stage still present after delete")
	}
	return nil
}

func (s *UploadService) scanWithRetry(ctx context.Context, meta UploadMetadata, snapshot *os.File) (ports.MalwareScanResult, int, error) {
	attempts := max(s.policy.ScanRetryAttempts, 1)
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return ports.MalwareScanResult{}, attempt - 1, err
		}
		content := &countingReader{r: io.NewSectionReader(snapshot, 0, meta.Size)}
		result, err := s.scanner.Scan(ctx, meta.StagePath, content)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && result.Status == ports.MalwareStatusClean && content.n != meta.Size {
			err = errors.New("scanner did not consume complete content")
		}
		if err == nil {
			return result, attempt, nil
		}
		lastErr = err
		if attempt < attempts {
			t := time.NewTimer(s.policy.ScanRetryBackoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return ports.MalwareScanResult{}, attempt, ctx.Err()
			case <-t.C:
			}
		}
	}
	return ports.MalwareScanResult{}, attempts, lastErr
}

func (s *UploadService) VerifyIntegrity(path string, content []byte) error {
	sum := sha256.Sum256(content)
	return s.VerifyIntegrityHash(path, hex.EncodeToString(sum[:]))
}

func (s *UploadService) VerifyIntegrityHash(path, checksumHex string) error {
	normalized, err := security.NormalizeTenantPath(path)
	if err != nil {
		return err
	}
	s.mu.RLock()
	meta, ok := s.metadata[normalized]
	s.mu.RUnlock()
	if !ok || meta.Checksum == "" {
		return nil
	}
	if checksumHex != meta.Checksum {
		return errors.New("checksum mismatch")
	}
	return nil
}

func (s *UploadService) tenantUsage(tenantID string) (int64, int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total, count int64
	for _, m := range s.metadata {
		if m.TenantID == tenantID && m.ScanStatus != ports.MalwareStatusQuarantined {
			total += m.Size
			count++
		}
	}
	return total, count
}

func (s *UploadService) storeMeta(m UploadMetadata, keys uploadKeys, errMessage string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metadata[m.Path] = m
	s.cacheReplayLocked(keys, m, errMessage)
	s.updateOperationalMetricsLocked()
}

func (s *UploadService) enqueueScanDLQLocked(meta UploadMetadata, reason string, attempts int, errMessage string) {
	s.dlqSeq++
	id := fmt.Sprintf("scan-dlq-%d", s.dlqSeq)
	s.dlq[id] = ScanDLQEntry{ID: id, Path: meta.Path, StagePath: meta.StagePath, Reason: reason, Attempts: attempts, LastError: errMessage, CreatedAt: time.Now().UTC()}
}

func (s *UploadService) updateOperationalMetricsLocked() {
	now := time.Now().UTC()
	var backlog int64
	for _, m := range s.metadata {
		if m.ScanStatus == ports.MalwareStatusQuarantined {
			backlog++
			observability.DefaultMetrics.ObserveQuarantineTimeMs(now.Sub(m.CreatedAt).Milliseconds())
		}
	}
	var dlq int64
	for _, e := range s.dlq {
		if !e.Resolved {
			dlq++
		}
	}
	observability.DefaultMetrics.SetScanBacklog(backlog)
	observability.DefaultMetrics.SetScanDLQSize(dlq)
}

func (s *UploadService) ListScanDLQ(includeResolved bool) []ScanDLQEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ScanDLQEntry, 0, len(s.dlq))
	for _, e := range s.dlq {
		if !includeResolved && e.Resolved {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (s *UploadService) RetryScanDLQ(ctx context.Context, id string) (UploadMetadata, error) {
	s.mu.RLock()
	e, ok := s.dlq[id]
	original, metaFound := s.metadata[e.Path]
	s.mu.RUnlock()
	if !ok {
		return UploadMetadata{}, errors.New("dlq entry not found")
	}
	if e.Resolved {
		return UploadMetadata{}, errors.New("dlq entry already resolved")
	}

	if !metaFound || original.ScanStatus != ports.MalwareStatusQuarantined || original.StagePath != e.StagePath {
		return UploadMetadata{}, errors.New("quarantine entry changed before retry")
	}
	if s.scanner == nil {
		return UploadMetadata{}, errors.New("malware scanner unavailable")
	}

	tctx, cancel := context.WithTimeout(ctx, s.policy.RequestTimeout)
	defer cancel()
	// Pin the stage while scanning, without blocking replacement of the destination.
	unpin, pinErr := s.beginCommit(tctx, e.StagePath)
	if pinErr != nil {
		return UploadMetadata{}, pinErr
	}
	defer unpin()
	stage, pinErr := s.pinRescan(tctx, original)
	if pinErr != nil {
		return UploadMetadata{}, pinErr
	}
	defer stage.release()
	snapshot, scanErr := s.snapshotStagedContent(tctx, original)
	var result ports.MalwareScanResult
	attempts := 0
	if scanErr == nil {
		defer closeScanSnapshot(snapshot)
		result, attempts, scanErr = s.scanWithRetry(tctx, original, snapshot)
	}
	release, lockErr := s.beginCommit(ctx, e.Path)
	if lockErr != nil {
		return UploadMetadata{}, lockErr
	}
	defer release()
	s.mu.RLock()
	entry := s.dlq[id]
	meta, ok := s.metadata[e.Path]
	s.mu.RUnlock()
	if !ok || entry.Resolved || meta.ScanStatus != ports.MalwareStatusQuarantined || meta.StagePath != e.StagePath || meta.Checksum != original.Checksum || meta.Size != original.Size {
		return UploadMetadata{}, errors.New("quarantine entry changed during retry")
	}

	// The path reservation excludes competing commits and manual resolution.
	// Do not hold the service lock while copying or retiring the snapshot.
	switch {
	case scanErr != nil:
		scanErr = fmt.Errorf("scan %q: %w", e.StagePath, scanErr)
	case result.Status != ports.MalwareStatusClean:
		scanErr = errors.New("scan verdict not clean")
	default:
		meta.ScanStatus, meta.ScannedBy = result.Status, result.Engine
		scanErr = s.publishSnapshot(tctx, &meta, snapshot, "")
	}
	return s.finishScanRetry(id, meta, attempts, scanErr)
}

func (s *UploadService) finishScanRetry(id string, meta UploadMetadata, attempts int, err error) (UploadMetadata, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.dlq[id]
	entry.Attempts += attempts
	if err != nil {
		entry.LastError = err.Error()
		s.dlq[id] = entry
		s.updateOperationalMetricsLocked()
		return UploadMetadata{}, err
	}
	meta = s.recordRescanLocked(meta)
	if meta.CleanupPending {
		entry.PendingCleanupID = meta.OperationID
	}
	entry.Resolved = true
	entry.ResolvedAt = time.Now().UTC()
	entry.LastError = ""
	s.dlq[id] = entry
	s.updateOperationalMetricsLocked()
	return meta, nil
}

// Preserve lifecycle changes made while publishing under the path reservation.
func (s *UploadService) recordRescanLocked(meta UploadMetadata) UploadMetadata {
	current := s.metadata[meta.Path]
	current.CleanupPending = meta.CleanupPending
	current.ScanStatus, current.ScannedBy = meta.ScanStatus, meta.ScannedBy
	s.metadata[meta.Path] = current
	return current
}

// Caller holds mu. A destination may have several failed generations.
// Only a successful terminal transition for the exact stage closes its entry.
func (s *UploadService) finishStageDLQLocked(m UploadMetadata) {
	for id, entry := range s.dlq {
		if entry.Resolved || entry.Path != m.Path || entry.StagePath != m.StagePath {
			continue
		}
		entry.Resolved = true
		entry.ResolvedAt = time.Now().UTC()
		if m.CleanupPending {
			entry.PendingCleanupID = m.OperationID
		}
		s.dlq[id] = entry
	}
}

func (s *UploadService) ResolveScanDLQ(ctx context.Context, actor, id string) (bool, error) {
	s.mu.RLock()
	entry, ok := s.dlq[id]
	s.mu.RUnlock()
	if !ok || entry.Resolved {
		return ok, nil
	}
	release, err := s.beginCommit(ctx, entry.Path, entry.StagePath)
	if err != nil {
		return false, err
	}
	defer release()
	s.mu.RLock()
	entry = s.dlq[id]
	s.mu.RUnlock()
	if entry.Resolved {
		return true, nil
	}
	if s.publications != nil {
		if err := s.resolveDLQStage(ctx, actor, entry); err != nil {
			return false, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.Resolved = true
	entry.ResolvedAt = time.Now().UTC()
	s.dlq[id] = entry
	s.updateOperationalMetricsLocked()
	return true, nil
}

func (s *UploadService) CleanupQuarantine(ctx context.Context, ttl time.Duration) (CleanupReport, error) {
	return s.cleanupPrefix(ctx, quarantinePrefix, ttl)
}

func (s *UploadService) MoveObject(ctx context.Context, actorID, sourcePath, destinationPath string) (UploadMetadata, error) {
	src, err := security.NormalizeTenantPath(sourcePath)
	if err != nil {
		return UploadMetadata{}, fmt.Errorf("normalize tenant path %q: %w", sourcePath, err)
	}
	dst, err := security.NormalizeTenantPath(destinationPath)
	if err != nil {
		return UploadMetadata{}, fmt.Errorf("normalize tenant path %q: %w", destinationPath, err)
	}
	srcTenant := tenantFromPath(src)
	dstTenant := tenantFromPath(dst)
	if srcTenant == "" || srcTenant != dstTenant {
		return UploadMetadata{}, errors.New("cross-tenant move is not allowed")
	}

	release, err := s.beginCommit(ctx, src, dst)
	if err != nil {
		return UploadMetadata{}, err
	}
	defer release()

	s.mu.Lock()
	meta, ok := s.metadata[src]
	if ok {
		meta.Path = dst
	}
	s.mu.Unlock()

	if err := s.st.Move(ctx, src, dst); err != nil {
		return UploadMetadata{}, fmt.Errorf("storage move %q -> %q: %w", src, dst, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if ok {
		delete(s.metadata, src)
		s.metadata[dst] = meta
	}
	s.appendGovernanceEventLocked(actorID, srcTenant, "move", dst, "allow", "")
	s.updateOperationalMetricsLocked()
	return meta, nil
}

// RestoreQuarantinedObject always requires a fresh clean verdict. The legacy
// forceReprocess argument is retained for callers but cannot bypass scanning.
func (s *UploadService) RestoreQuarantinedObject(ctx context.Context, actorID, objectPath string, _ bool) (UploadMetadata, error) {
	normalized, err := security.NormalizeTenantPath(objectPath)
	if err != nil {
		return UploadMetadata{}, fmt.Errorf("normalize tenant path %q: %w", objectPath, err)
	}
	tenantID := tenantFromPath(normalized)

	deny := func(reason string, err error) (UploadMetadata, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.appendGovernanceEventLocked(actorID, tenantID, "restore_quarantine", normalized, "deny", reason)
		return UploadMetadata{}, err
	}

	s.mu.RLock()
	meta, ok := s.metadata[normalized]
	s.mu.RUnlock()
	if !ok {
		return deny("metadata_missing", errors.New("object metadata not found"))
	}
	if meta.ScanStatus != ports.MalwareStatusQuarantined || strings.TrimSpace(meta.StagePath) == "" {
		return deny("not_quarantined", errors.New("object is not quarantined"))
	}
	if s.scanner == nil {
		return deny("scanner_unavailable", errors.New("malware scanner unavailable"))
	}

	tctx, cancel := context.WithTimeout(ctx, s.policy.RequestTimeout)
	defer cancel()
	if err := tctx.Err(); err != nil {
		return deny("scan_error", fmt.Errorf("restore scan: %w", err))
	}
	// Pin the stage while scanning, without blocking replacement of the destination.
	unpin, pinErr := s.beginCommit(tctx, meta.StagePath)
	if pinErr != nil {
		return UploadMetadata{}, pinErr
	}
	defer unpin()
	stage, pinErr := s.pinRescan(tctx, meta)
	if pinErr != nil {
		return UploadMetadata{}, pinErr
	}
	defer stage.release()
	snapshot, err := s.snapshotStagedContent(tctx, meta)
	if err != nil {
		return deny("scan_error", fmt.Errorf("snapshot %q: %w", meta.StagePath, err))
	}
	defer closeScanSnapshot(snapshot)
	result, _, err := s.scanWithRetry(tctx, meta, snapshot)
	if err != nil {
		return deny("scan_error", fmt.Errorf("scan %q: %w", meta.StagePath, err))
	}
	if err := tctx.Err(); err != nil {
		return deny("scan_error", fmt.Errorf("restore scan: %w", err))
	}
	if result.Status != ports.MalwareStatusClean {
		return deny("scan_not_clean", errors.New("scan verdict not clean"))
	}

	release, err := s.beginCommit(tctx, normalized)
	if err != nil {
		return deny("promotion_failed", fmt.Errorf("wait for restore commit: %w", err))
	}
	defer release()

	// Another upload can replace a quarantine entry with a different staged
	// object while the scanner runs. Never publish that stale verdict.
	s.mu.RLock()
	current, ok := s.metadata[normalized]
	s.mu.RUnlock()
	if !ok || current.ScanStatus != ports.MalwareStatusQuarantined || current.StagePath != meta.StagePath || current.Checksum != meta.Checksum || current.Size != meta.Size {
		return deny("metadata_changed", errors.New("quarantine metadata changed during scan"))
	}
	meta.ScanStatus, meta.ScannedBy = result.Status, result.Engine
	if err := s.publishSnapshot(WithPublicationActor(tctx, actorID), &meta, snapshot, ""); err != nil {
		return deny("promotion_failed", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta = s.recordRescanLocked(meta)
	s.finishStageDLQLocked(meta)
	s.appendGovernanceEventLocked(actorID, tenantID, "restore_quarantine", normalized, "allow", "clean_rescan")
	s.updateOperationalMetricsLocked()
	return meta, nil
}

func (s *UploadService) VerifyIntegritySample(ctx context.Context, actorID string, sampleSize int) IntegrityReport {
	if sampleSize <= 0 {
		sampleSize = 10
	}
	s.mu.RLock()
	paths := make([]string, 0, len(s.metadata))
	for p := range s.metadata {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) > sampleSize {
		paths = paths[:sampleSize]
	}
	metas := make([]UploadMetadata, 0, len(paths))
	for _, p := range paths {
		metas = append(metas, s.metadata[p])
	}
	s.mu.RUnlock()

	report := IntegrityReport{Failures: make([]IntegrityFailure, 0)}
	for _, meta := range metas {
		report.Checked++
		rc, err := s.st.Open(ctx, meta.Path)
		if err != nil {
			report.Failed++
			report.Failures = append(report.Failures, IntegrityFailure{Path: meta.Path, Reason: "object_missing"})
			observability.DefaultMetrics.IncIntegrityCheck(false)
			s.mu.Lock()
			s.appendGovernanceEventLocked(actorID, meta.TenantID, "integrity_verify", meta.Path, "deny", "object_missing")
			s.mu.Unlock()
			continue
		}
		h := sha256.New()
		cr := &countingReader{r: rc}
		_, copyErr := io.Copy(h, cr)
		_ = rc.Close()
		if copyErr != nil {
			report.Failed++
			report.Failures = append(report.Failures, IntegrityFailure{Path: meta.Path, Reason: "read_error"})
			observability.DefaultMetrics.IncIntegrityCheck(false)
			s.mu.Lock()
			s.appendGovernanceEventLocked(actorID, meta.TenantID, "integrity_verify", meta.Path, "deny", "read_error")
			s.mu.Unlock()
			continue
		}
		digest := hex.EncodeToString(h.Sum(nil))
		if meta.Checksum != "" && digest != meta.Checksum {
			report.Failed++
			report.Failures = append(report.Failures, IntegrityFailure{Path: meta.Path, Reason: "checksum_mismatch"})
			observability.DefaultMetrics.IncIntegrityCheck(false)
			s.mu.Lock()
			s.appendGovernanceEventLocked(actorID, meta.TenantID, "integrity_verify", meta.Path, "deny", "checksum_mismatch")
			s.mu.Unlock()
			continue
		}
		if meta.Size > 0 && cr.n != meta.Size {
			report.Failed++
			report.Failures = append(report.Failures, IntegrityFailure{Path: meta.Path, Reason: "size_mismatch"})
			observability.DefaultMetrics.IncIntegrityCheck(false)
			s.mu.Lock()
			s.appendGovernanceEventLocked(actorID, meta.TenantID, "integrity_verify", meta.Path, "deny", "size_mismatch")
			s.mu.Unlock()
			continue
		}
		observability.DefaultMetrics.IncIntegrityCheck(true)
		s.mu.Lock()
		s.appendGovernanceEventLocked(actorID, meta.TenantID, "integrity_verify", meta.Path, "allow", "ok")
		s.mu.Unlock()
	}
	return report
}

func (s *UploadService) DeleteObject(ctx context.Context, actorID, objectPath string) error {
	normalized, err := security.NormalizeTenantPath(objectPath)
	if err != nil {
		return err
	}
	tenantID := tenantFromPath(normalized)
	release, err := s.beginCommit(ctx, normalized)
	if err != nil {
		return err
	}
	defer release()

	s.mu.Lock()
	meta, ok := s.metadata[normalized]
	if ok {
		if meta.LegalHold || s.pathUnderLegalHold(normalized) {
			s.appendGovernanceEventLocked(actorID, tenantID, "delete", normalized, "deny", "legal_hold")
			s.mu.Unlock()
			return errors.New("deletion blocked by legal hold")
		}
		if !meta.RetainUntil.IsZero() && time.Now().UTC().Before(meta.RetainUntil) {
			s.appendGovernanceEventLocked(actorID, tenantID, "delete", normalized, "deny", "retention")
			s.mu.Unlock()
			return errors.New("deletion blocked by retention policy")
		}
	}
	s.mu.Unlock()
	if err := s.st.Delete(ctx, normalized); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.metadata, normalized)
	s.appendGovernanceEventLocked(actorID, tenantID, "delete", normalized, "allow", "")
	s.updateOperationalMetricsLocked()
	s.mu.Unlock()
	return nil
}

func (s *UploadService) CleanupLifecycle(ctx context.Context) (map[string]CleanupReport, error) {
	reports := map[string]CleanupReport{}
	if rep := s.applyArchiveLifecycle(time.Now().UTC()); rep.Deleted > 0 || rep.Skipped > 0 {
		reports["archive"] = rep
	}
	s.mu.RLock()
	lifecycle := s.governance.Lifecycle
	s.mu.RUnlock()
	if ttl := time.Duration(lifecycle.QuarantineTTLSeconds) * time.Second; ttl > 0 {
		rep, err := s.cleanupPrefix(ctx, quarantinePrefix, ttl)
		if err != nil {
			return nil, err
		}
		reports["quarantine"] = rep
	}
	if ttl := time.Duration(lifecycle.OrphanStagingTTLSeconds) * time.Second; ttl > 0 {
		rep, err := s.cleanupPrefix(ctx, "/staging", ttl)
		if err != nil {
			return nil, err
		}
		reports["staging"] = rep
	}
	return reports, nil
}

func (s *UploadService) applyArchiveLifecycle(now time.Time) CleanupReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := CleanupReport{}
	for p, meta := range s.metadata {
		if strings.EqualFold(meta.StorageClass, "archive") {
			report.Skipped++
			continue
		}
		tenantID := tenantFromPath(p)
		policy := s.tenantGovernancePolicy(tenantID)
		if policy.ArchiveAfterDays <= 0 {
			report.Skipped++
			continue
		}
		if meta.CreatedAt.IsZero() || now.Before(meta.CreatedAt.Add(time.Duration(policy.ArchiveAfterDays)*24*time.Hour)) {
			report.Skipped++
			continue
		}
		meta.StorageClass = "archive"
		if strings.TrimSpace(policy.ArchiveClass) != "" {
			meta.StorageClass = strings.TrimSpace(policy.ArchiveClass)
		}
		meta.ArchivedAt = now
		s.metadata[p] = meta
		report.Deleted++
		s.appendGovernanceEventLocked("system", tenantID, "archive_transition", p, "allow", meta.StorageClass)
		observability.DefaultMetrics.IncArchiveTransition()
	}
	return report
}

func (s *UploadService) cleanupPrefix(ctx context.Context, prefix string, ttl time.Duration) (CleanupReport, error) {
	if ttl <= 0 {
		return CleanupReport{}, errors.New("ttl must be > 0")
	}
	objects, err := s.listPrefixObjects(ctx, prefix)
	if err != nil {
		return CleanupReport{}, err
	}
	cutoff := time.Now().UTC().Add(-ttl)
	report := CleanupReport{}
	for _, obj := range objects {
		if obj.IsDir {
			continue
		}
		if s.cleanupExpiredObject(ctx, obj, prefix, cutoff) {
			report.Deleted++
		} else {
			report.Skipped++
		}
	}
	return report, nil
}

func (s *UploadService) cleanupExpiredObject(ctx context.Context, obj storage.ObjectInfo, prefix string, cutoff time.Time) bool {
	if !strings.HasPrefix(obj.Path, prefix+"/") {
		return false
	}
	ageRef := obj.ModifiedAt
	if ageRef.IsZero() {
		ageRef = obj.CreatedAt
	}
	if ageRef.IsZero() || ageRef.After(cutoff) {
		return false
	}
	if managedStage(obj.Path) {
		return s.discardTerminalStage(ctx, obj.Path, cutoff)
	}
	return s.st.Delete(ctx, obj.Path) == nil
}

func (s *UploadService) listPrefixObjects(ctx context.Context, root string) ([]storage.ObjectInfo, error) {
	queue := []string{root}
	out := make([]storage.ObjectInfo, 0)
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		prefix := queue[0]
		queue = queue[1:]
		items, err := s.st.List(ctx, prefix)
		if err != nil {
			continue
		}
		for _, it := range items {
			if it.IsDir {
				queue = append(queue, it.Path)
				continue
			}
			out = append(out, it)
		}
	}
	return out, ctx.Err()
}

func tenantFromPath(p string) string {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) < 2 || parts[0] != "tenants" {
		return ""
	}
	return parts[1]
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
