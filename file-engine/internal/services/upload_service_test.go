package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

type scannerStub struct{ result ports.MalwareScanResult }

func (s scannerStub) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return s.result, nil
}

type flakyScanner struct{ calls int }

func (s *flakyScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	s.calls++
	if s.calls < 3 {
		return ports.MalwareScanResult{}, errors.New("scanner unavailable")
	}
	return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "flaky"}, nil
}

type alwaysFailScanner struct{}

func (alwaysFailScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return ports.MalwareScanResult{}, errors.New("scanner down")
}

type failPublishStorage struct{ *localstorage.LocalStorage }

func (f failPublishStorage) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	if strings.HasPrefix(path, "/tenants/") {
		return errors.New("publication failed")
	}
	return f.LocalStorage.AtomicWrite(ctx, path, r)
}

func TestUploadServiceStagesScansAndCommits(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "stub"}}, UploadPolicy{MaxObjectSizeBytes: 10, TenantQuotaBytes: 100, RequestTimeout: time.Second, RequireCleanScan: true})

	meta, err := svc.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("ok"))
	if err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if meta.Checksum == "" || meta.ScanStatus != ports.MalwareStatusClean {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	r, err := st.Open(context.Background(), "/tenants/acme/docs/a.txt")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = r.Close() }()
	b, _ := io.ReadAll(r)
	if string(b) != "ok" {
		t.Fatalf("unexpected content %q", string(b))
	}
	if err := svc.VerifyIntegrity("/tenants/acme/docs/a.txt", b); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestUploadServiceBlocksWhenScanGateFails(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "stub"}}, UploadPolicy{MaxObjectSizeBytes: 10, TenantQuotaBytes: 100, RequestTimeout: time.Second, RequireCleanScan: true})
	_, err := svc.Upload(context.Background(), "/tenants/acme/docs/eicar.txt", []byte("eicar"))
	if err == nil {
		t.Fatalf("expected scan gate failure")
	}
}

type restoreVerdictScanner struct {
	result ports.MalwareScanResult
	err    error
	calls  int
	path   string
}

func (s *restoreVerdictScanner) Scan(_ context.Context, path string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	s.calls++
	s.path = path
	return s.result, s.err
}

type restorePolicyCase struct {
	name         string
	value        bool
	requireClean bool
}

type restoreVerdictCase struct {
	name        string
	status      ports.MalwareScanStatus
	scanErr     error
	unavailable bool
	wantSuccess bool
	reason      string
}

func TestRestoreQuarantinedObjectRequiresFreshCleanScan(t *testing.T) {
	verdicts := []restoreVerdictCase{
		{name: "clean", status: ports.MalwareStatusClean, wantSuccess: true, reason: "clean_rescan"},
		{name: "infected", status: ports.MalwareStatusInfected, reason: "scan_not_clean"},
		{name: "unknown", status: ports.MalwareStatusUnknown, reason: "scan_not_clean"},
		{name: "malformed", status: ports.MalwareScanStatus("invalid"), reason: "scan_not_clean"},
		{name: "error_even_with_clean", status: ports.MalwareStatusClean, scanErr: errors.New("scanner down"), reason: "scan_error"},
		{name: "timeout", scanErr: context.DeadlineExceeded, reason: "scan_error"},
		{name: "unavailable", unavailable: true, reason: "scanner_unavailable"},
	}
	for _, flag := range []restorePolicyCase{
		{name: "legacy_false", requireClean: true},
		{name: "legacy_true", value: true, requireClean: true},
		{name: "legacy_false_scan_policy_disabled"},
		{name: "legacy_true_scan_policy_disabled", value: true},
	} {
		t.Run(flag.name, func(t *testing.T) {
			for _, tc := range verdicts {
				t.Run(tc.name, func(t *testing.T) {
					checkRestoreVerdict(t, flag, tc)
				})
			}
		})
	}
}

func checkRestoreVerdict(t *testing.T, flag restorePolicyCase, tc restoreVerdictCase) {
	t.Helper()
	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "initial"}}, UploadPolicy{
		RequireCleanScan: true, RequestTimeout: time.Second, ScanRetryAttempts: 1,
	})
	const path = "/tenants/acme/docs/restore.txt"
	seed, err := svc.Upload(ctx, path, []byte("payload"))
	if err == nil || seed.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("expected quarantined seed, got %+v, err=%v", seed, err)
	}
	svc.policy.RequireCleanScan = flag.requireClean
	scanner := &restoreVerdictScanner{result: ports.MalwareScanResult{Status: tc.status, Engine: "rescan"}, err: tc.scanErr}
	if tc.unavailable {
		svc.scanner = nil
	} else {
		svc.scanner = scanner
	}

	attempts := 2
	if tc.wantSuccess {
		attempts = 1
	}
	for i := 0; i < attempts; i++ {
		meta, err := svc.RestoreQuarantinedObject(ctx, "operator", path, flag.value)
		assertRestoreResult(t, svc, path, meta, err, tc.wantSuccess)
		assertRestoreStorage(t, svc, path, seed.StagePath, tc.wantSuccess)
		assertRestoreEvent(t, svc, path, tc)
	}
	if tc.wantSuccess {
		if _, err := svc.RestoreQuarantinedObject(ctx, "operator", path, flag.value); err == nil {
			t.Fatal("expected already-published object to be rejected")
		}
	}
	if !tc.unavailable && (scanner.calls != attempts || scanner.path != seed.StagePath) {
		t.Fatalf("expected %d fresh scans of %q, got %d of %q", attempts, seed.StagePath, scanner.calls, scanner.path)
	}
}

func assertRestoreResult(t *testing.T, svc *UploadService, path string, meta UploadMetadata, err error, wantSuccess bool) {
	t.Helper()
	if wantSuccess {
		if err != nil || meta.ScanStatus != ports.MalwareStatusClean || meta.ScannedBy != "rescan" {
			t.Fatalf("expected clean restoration, got %+v, err=%v", meta, err)
		}
		return
	}
	if err == nil {
		t.Fatal("expected restoration denial")
	}
	if got := svc.metadata[path]; got.ScanStatus != ports.MalwareStatusQuarantined || got.ScannedBy != "initial" {
		t.Fatalf("denial changed quarantine metadata: %+v", got)
	}
}

func assertRestoreStorage(t *testing.T, svc *UploadService, path, stagePath string, wantPublished bool) {
	t.Helper()
	published, err := svc.st.Exists(t.Context(), path)
	if err != nil || published != wantPublished {
		t.Fatalf("published=%v, err=%v; want %v", published, err, wantPublished)
	}
	staged, err := svc.st.Exists(t.Context(), stagePath)
	if err != nil || staged == wantPublished {
		t.Fatalf("staged=%v, err=%v; want %v", staged, err, !wantPublished)
	}
}

func assertRestoreEvent(t *testing.T, svc *UploadService, path string, tc restoreVerdictCase) {
	t.Helper()
	events := svc.GovernanceEvents()
	if len(events) == 0 {
		t.Fatal("expected restore governance event")
	}
	event := events[len(events)-1]
	decision := "deny"
	if tc.wantSuccess {
		decision = "allow"
	}
	if event.Action != "restore_quarantine" || event.Decision != decision || event.Reason != tc.reason || event.ActorID != "operator" || event.TenantID != "acme" || event.Path != path {
		t.Fatalf("unexpected governance event: %+v", event)
	}
}

type restoreScanFunc func(context.Context, string) (ports.MalwareScanResult, error)

func (scan restoreScanFunc) Scan(ctx context.Context, path string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return scan(ctx, path)
}

func startPausedRestore(t *testing.T, svc *UploadService, seed UploadMetadata) func() error {
	t.Helper()
	started, resume := make(chan struct{}), make(chan struct{})
	svc.scanner = restoreScanFunc(func(ctx context.Context, stage string) (ports.MalwareScanResult, error) {
		if stage != seed.StagePath {
			return ports.MalwareScanResult{Status: ports.MalwareStatusInfected}, nil
		}
		close(started)
		select {
		case <-resume:
			return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
		case <-ctx.Done():
			return ports.MalwareScanResult{}, ctx.Err()
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := svc.RestoreQuarantinedObject(t.Context(), "operator", seed.Path, false)
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("restore returned before scanning: %v", err)
	}
	return func() error {
		close(resume)
		return <-done
	}
}

func quarantineForRestore(t *testing.T, svc *UploadService, content string) UploadMetadata {
	t.Helper()
	meta, err := svc.Upload(t.Context(), "/tenants/acme/docs/restore.txt", []byte(content))
	if err == nil || meta.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("expected quarantine, got %+v, err=%v", meta, err)
	}
	return meta
}

func TestRestoreRejectsStaleScan(t *testing.T) {
	for _, change := range []string{"delete", "replace"} {
		t.Run(change, func(t *testing.T) {
			checkStaleRestore(t, change)
		})
	}
}

func checkStaleRestore(t *testing.T, change string) {
	t.Helper()
	ctx := t.Context()
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, alwaysFailScanner{}, UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
	seed := quarantineForRestore(t, svc, "original")
	retry := svc.ListScanDLQ(false)[0]

	resume := startPausedRestore(t, svc, seed)
	var replacement UploadMetadata
	if change == "delete" {
		if err := svc.DeleteObject(ctx, "operator", seed.Path); err != nil {
			t.Fatal(err)
		}
	} else {
		replacement = quarantineForRestore(t, svc, "replacement")
	}
	if err := resume(); err == nil {
		t.Fatal("stale restore succeeded")
	}
	events := svc.GovernanceEvents()
	if len(events) == 0 || events[len(events)-1].Decision != "deny" || events[len(events)-1].Reason != "metadata_changed" {
		t.Fatalf("expected stale restore denial, got %+v", events)
	}

	svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}
	if _, err := svc.RetryScanDLQ(ctx, retry.ID); err == nil {
		t.Fatal("stale retry succeeded")
	}
	if got, ok := svc.metadata[seed.Path]; ok != (change == "replace") || got != replacement {
		t.Fatalf("restore changed current metadata: %+v", got)
	}
	assertRestoreStorage(t, svc, seed.Path, seed.StagePath, false)
}

type pausedPublishStorage struct {
	*localstorage.LocalStorage
	resume chan struct{}
}

func (st pausedPublishStorage) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	if strings.HasPrefix(path, "/tenants/") {
		<-st.resume
	}
	return st.LocalStorage.AtomicWrite(ctx, path, r)
}

func TestDeleteWaitsForRestoreCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := pausedPublishStorage{localstorage.New(t.TempDir()), make(chan struct{})}
		svc := NewUploadService(st, scannerStub{}, UploadPolicy{RequireCleanScan: true})
		seed := quarantineForRestore(t, svc, "payload")
		svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}
		restored, deleted := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := svc.RestoreQuarantinedObject(t.Context(), "operator", seed.Path, false)
			restored <- err
		}()
		synctest.Wait()
		go func() { deleted <- svc.DeleteObject(t.Context(), "operator", seed.Path) }()
		synctest.Wait()
		if len(deleted) != 0 {
			t.Error("delete finished during promotion")
		}
		close(st.resume)
		if err := <-restored; err != nil {
			t.Fatal(err)
		}
		if err := <-deleted; err != nil {
			t.Fatal(err)
		}
		if _, ok := svc.metadata[seed.Path]; ok {
			t.Fatal("deleted metadata was resurrected")
		}
		if exists, err := st.Exists(t.Context(), seed.Path); err != nil || exists {
			t.Fatalf("published object survived deletion: exists=%v, err=%v", exists, err)
		}
	})
}

func TestUploadServiceQuotaLimit(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 3, TenantObjectLimit: 10, RequestTimeout: time.Second})
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("ab")); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/b.txt", []byte("cd")); err == nil {
		t.Fatalf("expected quota error")
	}
}

func TestUploadServiceAtomicCommitOnPublishError(t *testing.T) {
	base := localstorage.New(t.TempDir())
	svc := NewUploadService(failPublishStorage{base}, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})
	_, err := svc.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("abc"))
	if err == nil {
		t.Fatalf("expected publication failure")
	}
}

func TestUploadServiceChecksumMismatch(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})
	_, err := svc.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("abc"))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.VerifyIntegrity("/tenants/acme/docs/a.txt", bytes.NewBufferString("zzz").Bytes()); err == nil {
		t.Fatalf("expected checksum mismatch")
	}
}

func TestUploadServiceIdempotencyKeyCannotBeReusedAcrossTargets(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})

	if _, err := svc.UploadStream(context.Background(), "/tenants/acme/docs/a.txt", bytes.NewReader([]byte("abc")), "same-key"); err != nil {
		t.Fatalf("first upload: %v", err)
	}

	if _, err := svc.UploadStream(context.Background(), "/tenants/acme/docs/b.txt", bytes.NewReader([]byte("abc")), "same-key"); err == nil {
		t.Fatalf("expected idempotency key target conflict")
	}
}

func TestUploadServiceIdempotencyReplayPreservesFailure(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "stub"}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second, RequireCleanScan: true})

	if _, err := svc.UploadStream(context.Background(), "/tenants/acme/docs/eicar.txt", bytes.NewReader([]byte("eicar")), "scan-key"); err == nil {
		t.Fatalf("expected malware scan failure")
	}

	if _, err := svc.UploadStream(context.Background(), "/tenants/acme/docs/eicar.txt", bytes.NewReader([]byte("different")), "scan-key"); err == nil {
		t.Fatalf("expected replay to return prior failure")
	}
}

func TestUploadServiceScannerRetryEventuallySucceeds(t *testing.T) {
	st := localstorage.New(t.TempDir())
	scanner := &flakyScanner{}
	svc := NewUploadService(st, scanner, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second, RequireCleanScan: true, ScanRetryAttempts: 3, ScanRetryBackoff: time.Millisecond})

	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/retry.txt", []byte("abc")); err != nil {
		t.Fatalf("expected retry success, got %v", err)
	}
	if scanner.calls != 3 {
		t.Fatalf("expected 3 scan attempts, got %d", scanner.calls)
	}
}

func TestUploadScannerTimeoutPreservesQuarantine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scanner := restoreScanFunc(func(ctx context.Context, _ string) (ports.MalwareScanResult, error) {
			<-ctx.Done()
			return ports.MalwareScanResult{}, ctx.Err()
		})
		svc := NewUploadService(localstorage.New(t.TempDir()), scanner, UploadPolicy{
			RequireCleanScan: true, ScanRetryAttempts: 1, RequestTimeout: time.Second,
		})
		meta := quarantineForRestore(t, svc, "payload")
		if entries := svc.ListScanDLQ(false); len(entries) != 1 || entries[0].StagePath != meta.StagePath {
			t.Fatalf("expected retry for timed-out scan, got %+v", entries)
		}
	})
}

func TestUploadServiceScannerFailureEnqueuesDLQ(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, alwaysFailScanner{}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second, RequireCleanScan: true, ScanRetryAttempts: 2, ScanRetryBackoff: time.Millisecond})

	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/fail.txt", []byte("abc")); err == nil {
		t.Fatal("expected upload failure")
	}
	dlq := svc.ListScanDLQ(false)
	if len(dlq) != 1 {
		t.Fatalf("expected 1 dlq entry, got %+v", dlq)
	}
	if dlq[0].Attempts != 2 {
		t.Fatalf("expected attempts to be recorded, got %+v", dlq[0])
	}
}

func TestUploadServiceCleanupQuarantineDeletesExpiredObjects(t *testing.T) {
	st := localstorage.New(t.TempDir())
	if err := st.AtomicWrite(context.Background(), "/quarantine/acme/old.bin", bytes.NewBufferString("x")); err != nil {
		t.Fatalf("seed quarantine: %v", err)
	}
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})

	rep, elapsed := awaitCleanupReport(t, 2*time.Second, 20*time.Millisecond, func() (CleanupReport, error) {
		return svc.CleanupQuarantine(context.Background(), 1*time.Millisecond)
	})
	if rep.Deleted == 0 {
		t.Fatalf("expected deleted > 0 after %s, got %+v", elapsed, rep)
	}
}

func awaitCleanupReport(t *testing.T, timeout, interval time.Duration, cleanup func() (CleanupReport, error)) (CleanupReport, time.Duration) {
	t.Helper()
	started := time.Now()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()
	var last CleanupReport
	attempts := 0
	for {
		rep, err := cleanup()
		attempts++
		if err != nil {
			t.Fatalf("cleanup attempt %d failed: %v", attempts, err)
		}
		last = rep
		if rep.Deleted > 0 {
			return rep, time.Since(started)
		}
		select {
		case <-ticker.C:
		case <-timeoutTimer.C:
			t.Fatalf("timed out waiting for cleanup deletion (timeout=%s interval=%s attempts=%d last_report=%+v)", timeout, interval, attempts, last)
		}
	}
}

func TestUploadServiceResumableUploadFinalize(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})

	session, err := svc.StartResumableUpload("/tenants/acme/docs/resume.txt", "")
	if err != nil {
		t.Fatalf("start resumable: %v", err)
	}
	if err := svc.UploadChunk(session, 0, []byte("hel")); err != nil {
		t.Fatalf("chunk 1: %v", err)
	}
	if err := svc.UploadChunk(session, 3, []byte("lo")); err != nil {
		t.Fatalf("chunk 2: %v", err)
	}
	meta, err := svc.FinalizeResumableUpload(context.Background(), session, "")
	if err != nil {
		t.Fatalf("finalize resumable: %v", err)
	}
	if meta.Path != "/tenants/acme/docs/resume.txt" {
		t.Fatalf("unexpected target path: %+v", meta)
	}
	r, err := st.Open(context.Background(), "/tenants/acme/docs/resume.txt")
	if err != nil {
		t.Fatalf("open finalized object: %v", err)
	}
	defer func() { _ = r.Close() }()
	b, _ := io.ReadAll(r)
	if string(b) != "hello" {
		t.Fatalf("expected hello, got %q", string(b))
	}
}

func TestUploadServiceResumableSessionIDsUseHighEntropyFormat(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})

	first, err := svc.StartResumableUpload("/tenants/acme/docs/a.txt", "")
	if err != nil {
		t.Fatalf("start first resumable: %v", err)
	}
	second, err := svc.StartResumableUpload("/tenants/acme/docs/b.txt", "")
	if err != nil {
		t.Fatalf("start second resumable: %v", err)
	}
	if first == second {
		t.Fatalf("expected unique session IDs, got %q", first)
	}
	if len(first) != len("upl_")+32 {
		t.Fatalf("unexpected session id length: %q", first)
	}
	if first[:4] != "upl_" {
		t.Fatalf("unexpected session id prefix: %q", first)
	}
	if _, err := hex.DecodeString(first[4:]); err != nil {
		t.Fatalf("expected hex-encoded random suffix, got %q: %v", first, err)
	}
}

func TestUploadServiceResumableCompleteReplayByIdempotencyKey(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{MaxObjectSizeBytes: 20, TenantQuotaBytes: 100, RequestTimeout: time.Second})

	session, err := svc.StartResumableUpload("/tenants/acme/docs/replay.txt", "")
	if err != nil {
		t.Fatalf("start resumable: %v", err)
	}
	if err := svc.UploadChunk(session, 0, []byte("hello")); err != nil {
		t.Fatalf("chunk: %v", err)
	}

	first, err := svc.FinalizeResumableUpload(context.Background(), session, "complete-key")
	if err != nil {
		t.Fatalf("finalize first: %v", err)
	}

	replay, err := svc.FinalizeResumableUpload(context.Background(), session, "complete-key")
	if err != nil {
		t.Fatalf("finalize replay: %v", err)
	}
	if replay.Path != first.Path || replay.Checksum != first.Checksum {
		t.Fatalf("expected replay metadata to match first finalize, first=%+v replay=%+v", first, replay)
	}
}

func TestUploadServiceRetentionBlocksDelete(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequestTimeout: time.Second})
	if err := svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{RetentionSeconds: 3600}, Tenants: map[string]TenantGovernancePolicy{}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/retain.txt", []byte("payload")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.DeleteObject(context.Background(), "admin", "/tenants/acme/docs/retain.txt"); err == nil {
		t.Fatalf("expected retention delete denial")
	}
	events := svc.GovernanceEvents()
	if len(events) == 0 || events[len(events)-1].Reason != "retention" {
		t.Fatalf("expected retention governance event, got %+v", events)
	}
}

func TestUploadServiceLegalHoldBlocksDelete(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequestTimeout: time.Second})
	if err := svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{}, Tenants: map[string]TenantGovernancePolicy{"acme": {LegalHold: true}}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/hold.txt", []byte("payload")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := svc.DeleteObject(context.Background(), "admin", "/tenants/acme/docs/hold.txt"); err == nil {
		t.Fatalf("expected legal hold delete denial")
	}
	events := svc.GovernanceEvents()
	if len(events) == 0 || events[len(events)-1].Reason != "legal_hold" {
		t.Fatalf("expected legal hold governance event, got %+v", events)
	}
}

func TestUploadServiceTenantPolicyQuotaFinalGate(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequestTimeout: time.Second})
	if err := svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{}, Tenants: map[string]TenantGovernancePolicy{"acme": {QuotaBytes: 3}}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("ab")); err != nil {
		t.Fatalf("first upload: %v", err)
	}
	if _, err := svc.Upload(context.Background(), "/tenants/acme/docs/b.txt", []byte("cd")); err == nil {
		t.Fatalf("expected quota denial")
	}
	events := svc.GovernanceEvents()
	if len(events) == 0 || events[len(events)-1].Reason != "quota_bytes" {
		t.Fatalf("expected quota governance event, got %+v", events)
	}
}

func TestUploadServiceArchiveLifecycleTransition(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequestTimeout: time.Second})
	if err := svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{ArchiveAfterDays: 1, ArchiveClass: "archive-cold"}, Tenants: map[string]TenantGovernancePolicy{}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	meta, err := svc.Upload(context.Background(), "/tenants/acme/docs/old.txt", []byte("payload"))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	svc.mu.Lock()
	m := svc.metadata[meta.Path]
	m.CreatedAt = time.Now().UTC().Add(-48 * time.Hour)
	svc.metadata[meta.Path] = m
	svc.mu.Unlock()

	reports, err := svc.CleanupLifecycle(context.Background())
	if err != nil {
		t.Fatalf("cleanup lifecycle: %v", err)
	}
	if reports["archive"].Deleted != 1 {
		t.Fatalf("expected archive transition report, got %+v", reports)
	}
	svc.mu.RLock()
	archived := svc.metadata[meta.Path]
	svc.mu.RUnlock()
	if archived.StorageClass != "archive-cold" || archived.ArchivedAt.IsZero() {
		t.Fatalf("expected archived metadata, got %+v", archived)
	}
}

func TestUploadServiceGovernanceDriftDetection(t *testing.T) {
	st := localstorage.New(t.TempDir())
	svc := NewUploadService(st, nil, UploadPolicy{RequestTimeout: time.Second})
	runtimePolicy := GovernancePolicy{Default: TenantGovernancePolicy{QuotaBytes: 10}, Tenants: map[string]TenantGovernancePolicy{}}
	if err := svc.SetGovernancePolicy(runtimePolicy); err != nil {
		t.Fatalf("set runtime policy: %v", err)
	}
	svc.SetGovernanceSource(GovernancePolicy{Default: TenantGovernancePolicy{QuotaBytes: 20}, Tenants: map[string]TenantGovernancePolicy{}}, "source-v1")
	if !svc.CheckGovernanceDrift("system") {
		t.Fatalf("expected drift")
	}
	effective := svc.EffectivePolicy("acme")
	if !effective.DriftDetected || effective.SourceVersion != "source-v1" {
		t.Fatalf("expected effective policy drift metadata, got %+v", effective)
	}
}

type contentScanFunc func(context.Context, string, io.Reader) (ports.MalwareScanResult, error)

func (f contentScanFunc) Scan(ctx context.Context, path string, content io.Reader) (ports.MalwareScanResult, error) {
	return f(ctx, path, content)
}

type tamperedStageStorage struct{ *localstorage.LocalStorage }

func (st tamperedStageStorage) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	if err := st.LocalStorage.AtomicWrite(ctx, path, r); err != nil {
		return err
	}
	if strings.HasPrefix(path, "/quarantine/") {
		return st.LocalStorage.AtomicWrite(ctx, path, strings.NewReader("tampered"))
	}
	return nil
}

func TestContentIdentityBindingRejectsChangedStage(t *testing.T) {
	for _, operation := range []string{"upload", "restore", "retry"} {
		t.Run(operation, func(t *testing.T) {
			ctx := t.Context()
			st := localstorage.New(t.TempDir())
			calls := 0
			scanner := contentScanFunc(func(context.Context, string, io.Reader) (ports.MalwareScanResult, error) {
				calls++
				return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
			})
			policy := UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1}
			var svc *UploadService
			var meta UploadMetadata
			var err error
			if operation == "upload" {
				svc = NewUploadService(tamperedStageStorage{st}, scanner, policy)
				meta, err = svc.Upload(ctx, "/tenants/acme/docs/restore.txt", []byte("original"))
			} else {
				svc = NewUploadService(st, alwaysFailScanner{}, policy)
				meta = quarantineForRestore(t, svc, "original")
				if err = st.AtomicWrite(ctx, meta.StagePath, strings.NewReader("tampered")); err != nil {
					t.Fatal(err)
				}
				svc.scanner = scanner
				if operation == "restore" {
					_, err = svc.RestoreQuarantinedObject(ctx, "operator", meta.Path, false)
				} else {
					_, err = svc.RetryScanDLQ(ctx, svc.ListScanDLQ(false)[0].ID)
				}
			}
			if err == nil || calls != 0 {
				t.Fatalf("changed stage was eligible for scan/publication: calls=%d err=%v", calls, err)
			}
			assertRestoreStorage(t, svc, meta.Path, meta.StagePath, false)
		})
	}
}

func TestContentIdentityBindingPublishesOnlyScannedSnapshot(t *testing.T) {
	const target = "/tenants/acme/docs/restore.txt"
	for _, operation := range []string{"upload", "restore", "retry"} {
		t.Run(operation, func(t *testing.T) {
			st := localstorage.New(t.TempDir())
			policy := UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1}
			svc := NewUploadService(st, alwaysFailScanner{}, policy)
			meta, err := publishWithStageReplacement(t, svc, operation, target, stageReplacingScanner(st))
			if err != nil || meta.ScanStatus != ports.MalwareStatusClean {
				t.Fatalf("publication failed: %+v %v", meta, err)
			}
			assertScannedSnapshotPublished(t, svc, target)
		})
	}
}

func stageReplacingScanner(st *localstorage.LocalStorage) contentScanFunc {
	return func(ctx context.Context, path string, content io.Reader) (ports.MalwareScanResult, error) {
		b, err := io.ReadAll(content)
		if err != nil || string(b) != "original" {
			return ports.MalwareScanResult{}, errors.New("scanner did not receive original content")
		}
		// Simulate replacement after the scanner received the verified bytes.
		if err := st.AtomicWrite(ctx, path, strings.NewReader("tampered")); err != nil {
			return ports.MalwareScanResult{}, err
		}
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
	}
}

func publishWithStageReplacement(t *testing.T, svc *UploadService, operation, target string, scanner contentScanFunc) (UploadMetadata, error) {
	t.Helper()
	ctx := t.Context()
	if operation == "upload" {
		svc.scanner = scanner
		return svc.Upload(ctx, target, []byte("original"))
	}
	seed := quarantineForRestore(t, svc, "original")
	svc.scanner = scanner
	if operation == "restore" {
		return svc.RestoreQuarantinedObject(ctx, "operator", seed.Path, false)
	}
	return svc.RetryScanDLQ(ctx, svc.ListScanDLQ(false)[0].ID)
}

func assertScannedSnapshotPublished(t *testing.T, svc *UploadService, target string) {
	t.Helper()
	r, err := svc.st.Open(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "original" {
		t.Fatalf("published bytes differ from scanned bytes: %q, %v", b, err)
	}
	if err := svc.VerifyIntegrity(target, b); err != nil {
		t.Fatal(err)
	}
}

func TestContentIdentityBindingRejectsIncompleteScan(t *testing.T) {
	for _, operation := range []string{"upload", "restore", "retry"} {
		t.Run(operation, func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				readOne bool
			}{{name: "zero"}, {name: "partial", readOne: true}} {
				t.Run(tc.name, func(t *testing.T) {
					st := localstorage.New(t.TempDir())
					scanner := contentScanFunc(func(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
						if tc.readOne {
							var b [1]byte
							if _, err := io.ReadFull(content, b[:]); err != nil {
								return ports.MalwareScanResult{}, err
							}
						}
						return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
					})
					svc := NewUploadService(st, alwaysFailScanner{}, UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
					const target = "/tenants/acme/docs/restore.txt"
					_, err := publishWithStageReplacement(t, svc, operation, target, scanner)
					meta, ok := svc.metadata[target]
					if err == nil || !ok || meta.ScanStatus != ports.MalwareStatusQuarantined {
						t.Fatalf("incomplete scan not denied: %+v %v", meta, err)
					}
					assertRestoreStorage(t, svc, target, meta.StagePath, false)
				})
			}
		})
	}
}

func TestContentIdentityBindingSnapshotBoundaries(t *testing.T) {
	const stage = "/quarantine/acme/identity"
	for _, tc := range []struct {
		name    string
		content string
		size    int64
		digest  string
		maxSize int64
		wantErr bool
	}{
		{name: "empty", content: "", size: 0, digest: contentIdentityDigest("")},
		{name: "at_limit", content: "abc", size: 3, digest: contentIdentityDigest("abc"), maxSize: 3},
		{name: "over_limit", content: "abc", size: 3, digest: contentIdentityDigest("abc"), maxSize: 2, wantErr: true},
		{name: "negative", content: "", size: -1, digest: contentIdentityDigest(""), wantErr: true},
		{name: "missing_digest", content: "abc", size: 3, wantErr: true},
		{name: "truncated", content: "ab", size: 3, digest: contentIdentityDigest("abc"), wantErr: true},
		{name: "longer", content: "abcd", size: 3, digest: contentIdentityDigest("abc"), wantErr: true},
		{name: "different_digest", content: "abd", size: 3, digest: contentIdentityDigest("abc"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := localstorage.New(t.TempDir())
			if err := st.AtomicWrite(t.Context(), stage, strings.NewReader(tc.content)); err != nil {
				t.Fatal(err)
			}
			svc := NewUploadService(st, nil, UploadPolicy{MaxObjectSizeBytes: tc.maxSize})
			snapshot, err := svc.snapshotStagedContent(t.Context(), UploadMetadata{StagePath: stage, Size: tc.size, Checksum: tc.digest})
			if snapshot != nil {
				defer func() { _ = snapshot.Close() }()
			}
			if tc.wantErr {
				if err == nil || snapshot != nil {
					t.Fatalf("invalid identity accepted: snapshot=%v err=%v", snapshot, err)
				}
				return
			}
			if err != nil || snapshot == nil {
				t.Fatalf("valid identity rejected: %v", err)
			}
			got, err := io.ReadAll(io.NewSectionReader(snapshot, 0, tc.size))
			if err != nil || string(got) != tc.content {
				t.Fatalf("snapshot bytes=%q err=%v", got, err)
			}
		})
	}
}

func contentIdentityDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestContentIdentityBindingRetryRescansFromStart(t *testing.T) {
	const stage = "/quarantine/acme/retry"
	const payload = "original"
	st := localstorage.New(t.TempDir())
	if err := st.AtomicWrite(t.Context(), stage, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	meta := UploadMetadata{StagePath: stage, Size: int64(len(payload)), Checksum: contentIdentityDigest(payload)}
	calls := 0
	scanner := contentScanFunc(func(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
		calls++
		if calls == 1 {
			var b [1]byte
			if _, err := io.ReadFull(content, b[:]); err != nil {
				return ports.MalwareScanResult{}, err
			}
			return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
		}
		got, err := io.ReadAll(content)
		if err != nil || string(got) != payload {
			return ports.MalwareScanResult{}, errors.New("retry did not scan original bytes")
		}
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, nil
	})
	svc := NewUploadService(st, scanner, UploadPolicy{ScanRetryAttempts: 2, ScanRetryBackoff: time.Millisecond})
	snapshot, err := svc.snapshotStagedContent(t.Context(), meta)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snapshot.Close() }()
	result, attempts, err := svc.scanWithRetry(t.Context(), meta, snapshot)
	if err != nil || result.Status != ports.MalwareStatusClean || attempts != 2 || calls != 2 {
		t.Fatalf("retry expected fresh complete scan: attempts=%d calls=%d result=%+v err=%v", attempts, calls, result, err)
	}
}
