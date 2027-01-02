package services

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const (
	receiptPath = "/tenants/acme/docs/receipt.txt"
	replayKey   = "test-retirement-key"
)

type retirementFault struct {
	*local.LocalStorage
	writes, removals atomic.Int32
	afterWrite       func()
	loseResponse     bool
	failSave         int
	saves            atomic.Int32
}

func (f *retirementFault) WriteGeneration(ctx context.Context, name string, src io.Reader, tag string) error {
	err := f.LocalStorage.WriteGeneration(ctx, name, src, tag)
	if err == nil && strings.HasPrefix(tag, "head:") {
		f.writes.Add(1)
		if f.afterWrite != nil {
			f.afterWrite()
		}
	}
	return err
}

func (f *retirementFault) RetireGeneration(ctx context.Context, id storage.PublicationIdentity) error {
	f.removals.Add(1)
	if err := f.LocalStorage.RetireGeneration(ctx, id); err != nil {
		return err
	}
	if f.loseResponse {
		return context.DeadlineExceeded
	}
	return nil
}

type failingReceipts struct {
	storage.Receipts
	fault *retirementFault
}

func (j *failingReceipts) Replace(k string, v []byte) error {
	if int(j.fault.saves.Add(1)) == j.fault.failSave {
		return errors.New("injected receipt persistence failure")
	}
	return j.Receipts.Replace(k, v)
}

func (f *retirementFault) WithReceipts(ctx context.Context, fn func(storage.Receipts) error) error {
	return f.LocalStorage.WithReceipts(ctx, func(j storage.Receipts) error {
		return fn(&failingReceipts{j, f})
	})
}

func recordingService(st storage.Storage) *UploadService {
	svc := NewUploadService(st, scannerStub{ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequireCleanScan: true})
	svc.ConfigurePublicationRecovery()
	return svc
}

func actorContext(t *testing.T) context.Context {
	t.Helper()
	return WithPublicationActor(t.Context(), "alice")
}

// Advance only the persisted retry deadline. The tests never wait on a clock.
func allowRetry(t *testing.T, st storage.PublicationStore) {
	t.Helper()
	err := st.WithReceipts(t.Context(), func(j storage.Receipts) error {
		key := requestKeys(actorContext(t), receiptPath, replayKey).current
		r, err := readReceipt(j, key)
		if err != nil {
			return err
		}
		if r == nil || r.NextAttempt.IsZero() {
			return errors.New("missing retry deadline")
		}
		r.NextAttempt = time.Time{}
		return r.save(j, key)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func canceledPublication(t *testing.T, f *retirementFault) UploadMetadata {
	t.Helper()
	ctx, cancel := context.WithCancel(actorContext(t))
	defer cancel()
	f.afterWrite = cancel
	m, err := recordingService(f).UploadStream(ctx, receiptPath, strings.NewReader("payload"), replayKey)
	if err != nil || !m.CleanupPending {
		t.Fatalf("post-commit cancellation: %+v %v", m, err)
	}
	return m
}

func TestConcurrentRetirementAfterRestart(t *testing.T) {
	root := t.TempDir()
	f := &retirementFault{LocalStorage: local.New(root)}
	original := canceledPublication(t, f)
	allowRetry(t, f)
	ctx := actorContext(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			svc := recordingService(f)
			svc.scanner = alwaysFailScanner{}
			m, err := svc.UploadStream(ctx, receiptPath, strings.NewReader("replacement"), replayKey)
			if err != nil || !m.Replayed || m.CleanupPending || m.OperationID != original.OperationID {
				t.Errorf("replay: %+v %v", m, err)
			}
		})
	}
	wg.Wait()
	if f.writes.Load() != 1 || f.removals.Load() != 2 {
		t.Fatalf("writes=%d removals=%d", f.writes.Load(), f.removals.Load())
	}
	if exists, err := f.Exists(ctx, original.StagePath); err != nil || exists {
		t.Fatalf("stage exists: %v %v", exists, err)
	}
	b, err := recordingService(local.New(root)).RetirementBacklog(ctx)
	if err != nil || b.Count != 0 {
		t.Fatalf("backlog %+v %v", b, err)
	}
}

func TestRetirementPreservesReplacements(t *testing.T) {
	for _, replace := range []string{"stage", "head"} {
		t.Run(replace, func(t *testing.T) {
			f := &retirementFault{LocalStorage: local.New(t.TempDir())}
			m := canceledPublication(t, f)
			target := m.StagePath
			if replace == "head" {
				target = m.Path
			}
			if err := f.AtomicWrite(t.Context(), target, strings.NewReader("payload")); err != nil {
				t.Fatal(err)
			}
			assertReplacementSurvivesRetries(t, f, m.StagePath)
		})
	}
}

func assertReplacementSurvivesRetries(t *testing.T, f *retirementFault, stagePath string) {
	t.Helper()
	svc := recordingService(f)
	for range retirementLimit {
		allowRetry(t, f)
		got, err := svc.UploadStream(actorContext(t), receiptPath, nil, replayKey)
		if err != nil || !got.CleanupPending {
			t.Fatalf("replacement: %+v %v", got, err)
		}
	}
	if _, err := svc.UploadStream(actorContext(t), receiptPath, nil, replayKey); err != nil || f.removals.Load() != retirementLimit {
		t.Fatalf("retirement budget exceeded: removals=%d, err=%v", f.removals.Load(), err)
	}
	b, err := svc.RetirementBacklog(t.Context())
	if err != nil || b.Exhausted != 1 || b.Bytes != 7 || f.removals.Load() != retirementLimit {
		t.Fatalf("backlog: %+v %v", b, err)
	}
	if ok, err := f.Exists(t.Context(), stagePath); err != nil || !ok {
		t.Fatal("stage lost", err)
	}
}

func TestReceiptPersistenceFailure(t *testing.T) {
	for _, step := range []int{1, 2, 3, 4, 5} {
		t.Run(string(rune('0'+step)), func(t *testing.T) {
			f := &retirementFault{LocalStorage: local.New(t.TempDir()), failSave: step}
			m, err := recordingService(f).UploadStream(actorContext(t), receiptPath, strings.NewReader("payload"), replayKey)
			if step <= 2 {
				if err == nil || f.writes.Load() != 0 {
					t.Fatal("published without intent")
				}
				return
			}
			if err != nil || !m.CleanupPending {
				t.Fatalf("false completion: %+v %v", m, err)
			}
			assertReplayAfterReceiptFailure(t, f, step)
		})
	}
}

func assertReplayAfterReceiptFailure(t *testing.T, f *retirementFault, step int) {
	t.Helper()
	f.failSave = 0
	if step == 5 {
		allowRetry(t, f)
	}
	replay, err := recordingService(f).UploadStream(actorContext(t), receiptPath, nil, replayKey)
	if step == 3 {
		if !errors.Is(err, ErrPublicationUncertain) || f.removals.Load() != 0 {
			t.Fatal("ambiguous intent allowed deletion", err)
		}
	} else if err != nil || replay.CleanupPending {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if f.writes.Load() != 1 {
		t.Fatal("duplicate publication")
	}
}

func TestResumableRetirementAfterLostDeleteResponse(t *testing.T) {
	root := t.TempDir()
	f := &retirementFault{LocalStorage: local.New(root), loseResponse: true}
	svc := recordingService(f)
	id, err := svc.StartResumableUpload(receiptPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UploadChunk(id, 0, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	m, err := svc.FinalizeResumableUpload(actorContext(t), id, replayKey)
	if err != nil || !m.CleanupPending {
		t.Fatalf("completion: %+v %v", m, err)
	}
	allowRetry(t, f)
	svc = recordingService(local.New(root))
	if p, err := svc.ResolveResumablePath(actorContext(t), id, replayKey); err != nil || p != receiptPath {
		t.Fatal(p, err)
	}
	if _, err := svc.FinalizeResumableUpload(WithPublicationActor(t.Context(), "bob"), id, replayKey); !errors.Is(err, errReceiptMismatch) {
		t.Fatal("actor mismatch", err)
	}
	if _, err := svc.FinalizeResumableUpload(actorContext(t), "other", replayKey); !errors.Is(err, errReceiptMismatch) {
		t.Fatal("session mismatch", err)
	}
	got, err := svc.FinalizeResumableUpload(actorContext(t), id, replayKey)
	if err != nil || got.CleanupPending || !got.Replayed || got.OperationID != m.OperationID {
		t.Fatalf("replay: %+v %v", got, err)
	}
}

func TestRetirementHonorsCurrentHoldAndSweeperExclusion(t *testing.T) {
	f := &retirementFault{LocalStorage: local.New(t.TempDir())}
	m := canceledPublication(t, f)
	allowRetry(t, f)
	svc := recordingService(f)
	if err := svc.SetGovernancePolicy(GovernancePolicy{PathHolds: []string{receiptPath}}); err != nil {
		t.Fatal(err)
	}
	ctx := actorContext(t)
	got, err := svc.RetryRetirement(ctx, "admin", receiptPath, m.OperationID)
	if err != nil || !got.CleanupPending || f.removals.Load() != 1 {
		t.Fatalf("hold: %+v %v", got, err)
	}
	for _, sweep := range []func() (CleanupReport, error){
		func() (CleanupReport, error) { return svc.CleanupQuarantine(ctx, time.Nanosecond) },
		func() (CleanupReport, error) { return svc.cleanupPrefix(ctx, quarantinePrefix, time.Nanosecond) },
	} {
		report, err := sweep()
		if err != nil || report.Deleted != 0 || report.Skipped == 0 {
			t.Fatalf("sweeper: %+v %v", report, err)
		}
	}
}

func TestRecordedRetirementAfterRescan(t *testing.T) {
	for _, flow := range []string{"retry", "restore"} {
		t.Run(flow, func(t *testing.T) {
			f := &retirementFault{LocalStorage: local.New(t.TempDir())}
			svc := recordingService(f)
			seed, m := rescanUnderHold(t, svc, flow)
			verifyRetirementAfterHold(t, svc, f, seed.Path, m.OperationID)
			if flow == "retry" {
				entry := svc.ListScanDLQ(true)[0]
				if !entry.Resolved || entry.PendingCleanupID != "" {
					t.Fatalf("unexpected scan entry %+v", entry)
				}
			}
		})
	}
}

func verifyRetirementAfterHold(t *testing.T, svc *UploadService, f *retirementFault, path, operationID string) {
	t.Helper()
	if err := svc.SetGovernancePolicy(GovernancePolicy{}); err != nil {
		t.Fatal(err)
	}
	svc.scanner = alwaysFailScanner{}
	got, err := svc.RetryRetirement(t.Context(), "operator", path, operationID)
	if err != nil || got.CleanupPending || f.writes.Load() != 1 || f.removals.Load() != 1 {
		t.Fatalf("retirement: %+v %v", got, err)
	}
	if bytes, count := svc.tenantUsage("acme"); bytes != 7 || count != 1 {
		t.Fatalf("usage: %d bytes, %d objects", bytes, count)
	}
}

func rescanUnderHold(t *testing.T, svc *UploadService, flow string) (UploadMetadata, UploadMetadata) {
	t.Helper()
	clean := svc.scanner
	svc.scanner = alwaysFailScanner{}
	svc.policy.ScanRetryAttempts = 1
	seed := quarantineForRestore(t, svc, "payload")
	svc.scanner = clean
	if err := svc.SetGovernancePolicy(GovernancePolicy{PathHolds: []string{seed.Path}}); err != nil {
		t.Fatal(err)
	}
	var m UploadMetadata
	var err error
	if flow == "retry" {
		m, err = svc.RetryScanDLQ(actorContext(t), svc.ListScanDLQ(false)[0].ID)
	} else {
		m, err = svc.RestoreQuarantinedObject(t.Context(), "alice", seed.Path, false)
	}
	if err != nil || m.ScanStatus != ports.MalwareStatusClean || !m.CleanupPending {
		t.Fatalf("rescan: %+v %v", m, err)
	}
	return seed, m
}

func TestPublicationRejectsMalformedReceipt(t *testing.T) {
	f := &retirementFault{LocalStorage: local.New(t.TempDir())}
	canceledPublication(t, f)
	key := requestKeys(actorContext(t), receiptPath, replayKey).current
	err := f.WithReceipts(t.Context(), func(j storage.Receipts) error {
		original, err := readReceipt(j, key)
		if err != nil || original == nil {
			t.Fatalf("valid receipt rejected: %v", err)
		}
		for _, tc := range []struct {
			name string
			edit func(*publicationReceipt)
		}{
			{"key", func(r *publicationReceipt) { r.Key = "wrong" }},
			{"actor", func(r *publicationReceipt) { r.Actor = "" }},
			{"tenant", func(r *publicationReceipt) { r.Meta.TenantID = "other" }},
			{"stage", func(r *publicationReceipt) { r.Meta.StagePath = "/quarantine/acme/wrong" }},
			{"negative attempts", func(r *publicationReceipt) { r.Attempts = -1 }},
			{"exhausted attempts", func(r *publicationReceipt) { r.Attempts = retirementLimit + 1 }},
			{"cleanup consistency", func(r *publicationReceipt) { r.Meta.CleanupPending = !r.Meta.CleanupPending }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := *original
				tc.edit(&bad)
				if err := bad.save(j, key); err != nil {
					t.Fatal(err)
				}
				if got, err := readReceipt(j, key); got != nil || !errors.Is(err, errReceiptMismatch) {
					t.Fatalf("malformed receipt accepted: %+v %v", got, err)
				}
			})
		}
		return original.save(j, key)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// publicationReceiptForTest reads the actual journal, not service memory.
func publicationReceiptForTest(t *testing.T, st storage.PublicationStore) publicationReceipt {
	t.Helper()
	var receipt publicationReceipt
	err := st.WithReceipts(t.Context(), func(j storage.Receipts) error {
		r, err := readReceipt(j, requestKeys(actorContext(t), receiptPath, replayKey).current)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("receipt missing")
		}
		receipt = *r
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestRetirementPersistsExponentialBackoff(t *testing.T) {
	root := t.TempDir()
	f := &retirementFault{LocalStorage: local.New(root)}
	before := time.Now().UTC()
	m := canceledPublication(t, f)
	after := time.Now().UTC()
	assertBackoff := func(attempt int, delay time.Duration, start, end time.Time) {
		t.Helper()
		r := publicationReceiptForTest(t, local.New(root))
		if r.Attempts != attempt || !r.Meta.CleanupPending || !r.RetiredAt.IsZero() {
			t.Fatalf("unexpected persisted attempt: %+v", r)
		}
		if r.NextAttempt.Before(start.Add(delay)) || r.NextAttempt.After(end.Add(delay)) {
			t.Fatalf("incorrect persisted backoff: attempt=%d deadline=%v want [%v, %v]", attempt, r.NextAttempt, start.Add(delay), end.Add(delay))
		}
	}
	assertBackoff(1, time.Second, before, after)
	// Force a genuine generation mismatch; no removal may succeed.
	if err := f.AtomicWrite(t.Context(), m.StagePath, strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	for _, delay := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second} {
		previous := publicationReceiptForTest(t, local.New(root))
		allowRetry(t, f)
		before := time.Now().UTC()
		got, err := recordingService(f).UploadStream(actorContext(t), receiptPath, nil, replayKey)
		after := time.Now().UTC()
		if err != nil || !got.Replayed || !got.CleanupPending || got.OperationID != m.OperationID {
			t.Fatalf("recovery replay: %+v, %v", got, err)
		}
		assertBackoff(previous.Attempts+1, delay, before, after)
	}
	allowRetry(t, f)
	if _, err := recordingService(f).UploadStream(actorContext(t), receiptPath, nil, replayKey); err != nil || f.removals.Load() != 5 || f.writes.Load() != 1 {
		t.Fatalf("retirement budget exceeded or republished: removals=%d writes=%d err=%v", f.removals.Load(), f.writes.Load(), err)
	}
	assertRestartCopy(t, f, m.StagePath, true)
}

func TestRetirementDefersBeforeDeadline(t *testing.T) {
	root := t.TempDir()
	f := &retirementFault{LocalStorage: local.New(root)}
	m := canceledPublication(t, f)
	key := requestKeys(actorContext(t), receiptPath, replayKey).current
	// Persist a comfortably future deadline so the denial is independent of
	// scheduler speed. The exponential calculation is tested separately.
	if err := f.WithReceipts(t.Context(), func(j storage.Receipts) error {
		r, err := readReceipt(j, key)
		if err != nil {
			return err
		}
		if r == nil {
			return errors.New("receipt missing")
		}
		r.NextAttempt = time.Now().UTC().Add(time.Hour)
		return r.save(j, key)
	}); err != nil {
		t.Fatal(err)
	}
	before := publicationReceiptForTest(t, local.New(root))
	f.LocalStorage = local.New(root)
	got, err := recordingService(f).UploadStream(actorContext(t), receiptPath, nil, replayKey)
	after := publicationReceiptForTest(t, local.New(root))
	if err != nil || !got.Replayed || !got.CleanupPending || got.OperationID != m.OperationID ||
		after.Attempts != before.Attempts || !after.NextAttempt.Equal(before.NextAttempt) ||
		f.removals.Load() != 1 || f.writes.Load() != 1 {
		t.Fatalf("retry before persisted deadline: before=%+v after=%+v result=%+v err=%v", before, after, got, err)
	}
	assertRestartCopy(t, f, m.StagePath, true)
}

func TestPublicationWarnsOnPostCommitEvidenceFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failSave int
		warnings int
	}{
		{"success", 0, 0},
		{"precommit", 1, 0},
		{"postcommit", 3, 1},
		{"retirement", 4, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureRecoveryLogs(t)
			f := &retirementFault{LocalStorage: local.New(t.TempDir()), failSave: tc.failSave}
			svc := recordingService(f)
			svc.log = logger.New("info")
			m, err := svc.UploadStream(actorContext(t), receiptPath, strings.NewReader("payload"), replayKey)
			if tc.failSave == 1 {
				if err == nil || f.writes.Load() != 0 {
					t.Fatalf("published without intent: %+v %v", m, err)
				}
			} else if err != nil || f.writes.Load() != 1 || m.CleanupPending != (tc.failSave != 0) {
				t.Fatalf("publication result: %+v %v", m, err)
			}
			count := 0
			for _, event := range recoveryLogEntries(t, logs) {
				if event.Level == "warn" && strings.HasPrefix(event.Message, "upload retirement pending ") {
					count++
					if !strings.Contains(event.Message, "operation_id="+m.OperationID+" ") ||
						!strings.Contains(event.Message, "injected receipt persistence failure") {
						t.Fatalf("incorrect retirement warning: %+v", event)
					}
				}
			}
			if count != tc.warnings {
				t.Fatalf("incorrect post-commit warning count: got %d want %d", count, tc.warnings)
			}
			if tc.failSave >= 3 {
				if f.removals.Load() != 0 {
					t.Fatal("removal attempted without persisted receipt evidence")
				}
				assertRestartCopy(t, f, m.StagePath, true)
				assertReplayAfterReceiptFailure(t, f, tc.failSave)
			}
		})
	}
}
