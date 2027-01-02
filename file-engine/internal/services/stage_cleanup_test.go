package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func expireStage(t *testing.T, root string, m UploadMetadata) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, m.StagePath), old, old); err != nil {
		t.Fatal(err)
	}
}

func sweepStage(t *testing.T, svc *UploadService, lifecycle bool, want CleanupReport) {
	t.Helper()
	var got CleanupReport
	var err error
	if lifecycle {
		var reports map[string]CleanupReport
		reports, err = svc.CleanupLifecycle(t.Context())
		got = reports["quarantine"]
	} else {
		got, err = svc.CleanupQuarantine(t.Context(), time.Minute)
	}
	if err != nil || got != want {
		t.Fatalf("lifecycle=%t: got %+v, %v; want %+v", lifecycle, got, err, want)
	}
}

func TestTerminalStageSweep(t *testing.T) {
	for _, name := range []string{"quarantine", "lifecycle"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			st := local.New(root)
			svc := recordingService(st)
			policy := GovernancePolicy{Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60}}
			if err := svc.SetGovernancePolicy(policy); err != nil {
				t.Fatal(err)
			}
			svc.scanner = alwaysFailScanner{}
			m := quarantineForRestore(t, svc, "payload")
			lifecycle := name == "lifecycle"
			expireStage(t, root, m)
			sweepStage(t, svc, lifecycle, CleanupReport{Skipped: 1})
			if ok, err := svc.ResolveScanDLQ(t.Context(), "operator", svc.ListScanDLQ(false)[0].ID); err != nil || !ok {
				t.Fatal("resolution failed")
			}
			policy.PathHolds = []string{m.Path}
			if err := svc.SetGovernancePolicy(policy); err != nil {
				t.Fatal(err)
			}
			sweepStage(t, svc, lifecycle, CleanupReport{Skipped: 1})
			policy.PathHolds = nil
			if err := svc.SetGovernancePolicy(policy); err != nil {
				t.Fatal(err)
			}
			sweepStage(t, svc, lifecycle, CleanupReport{Deleted: 1})
			if ok, err := st.Exists(t.Context(), m.StagePath); ok || err != nil {
				t.Fatalf("stage exists: %t %v", ok, err)
			}
			if _, ok := svc.metadata[m.Path]; ok {
				t.Fatal("stale quarantine metadata")
			}
			sweepStage(t, svc, lifecycle, CleanupReport{})
		})
	}
}

func infectedStage(t *testing.T, svc *UploadService) UploadMetadata {
	t.Helper()
	svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected}}
	return quarantineForRestore(t, svc, "payload")
}

func TestDiscardInfectedStageDuringRestore(t *testing.T) {
	root := t.TempDir()
	st := local.New(root)
	svc := recordingService(st)
	m := infectedStage(t, svc)
	sweepStage(t, svc, false, CleanupReport{Skipped: 1})
	expireStage(t, root, m)
	svc.scanner = contentScanFunc(func(_ context.Context, _ string, _ io.Reader) (ports.MalwareScanResult, error) {
		sweepStage(t, svc, false, CleanupReport{Skipped: 1})
		return ports.MalwareScanResult{Status: ports.MalwareStatusInfected}, nil
	})
	if _, err := svc.RestoreQuarantinedObject(t.Context(), "operator", m.Path, false); err == nil {
		t.Fatal("infected restore succeeded")
	}
	sweepStage(t, svc, false, CleanupReport{Deleted: 1})
}

func TestSweepRejectsUnownedStage(t *testing.T) {
	for _, reason := range []string{"replacement", "unowned", "published head", "retention", "unknown verdict"} {
		t.Run(reason, func(t *testing.T) {
			root := t.TempDir()
			st := local.New(root)
			svc := recordingService(st)
			var m UploadMetadata
			if reason == "unknown verdict" {
				svc.scanner = scannerStub{}
				m = quarantineForRestore(t, svc, "payload")
			} else {
				m = infectedStage(t, svc)
			}
			var err error
			switch reason {
			case "replacement":
				err = st.AtomicWrite(t.Context(), m.StagePath, strings.NewReader("payload"))
			case "unowned":
				err = st.WriteGeneration(t.Context(), m.StagePath, strings.NewReader("payload"), "stage:"+m.OperationID)
				svc = recordingService(st)
			case "published head":
				err = st.WriteGeneration(t.Context(), m.Path, strings.NewReader("payload"), "head:"+m.OperationID)
			case "retention":
				err = svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{RetentionSeconds: 3600}})
			}
			if err != nil {
				t.Fatal(err)
			}
			expireStage(t, root, m)
			sweepStage(t, svc, false, CleanupReport{Skipped: 1})
			if ok, err := st.Exists(t.Context(), m.StagePath); !ok || err != nil {
				t.Fatalf("lost stage: %t %v", ok, err)
			}
		})
	}
}

type interruptedHead struct{ *local.LocalStorage }

func (st interruptedHead) WriteGeneration(ctx context.Context, path string, src io.Reader, tag string) error {
	if strings.HasPrefix(tag, "head:") {
		return errors.New("lost publication response")
	}
	return st.LocalStorage.WriteGeneration(ctx, path, src, tag)
}

func TestSweepPreservesUncertainRestore(t *testing.T) {
	root := t.TempDir()
	st := interruptedHead{local.New(root)}
	svc := recordingService(st)
	clean := svc.scanner
	m := infectedStage(t, svc)
	svc.scanner = clean
	if _, err := svc.RestoreQuarantinedObject(t.Context(), "operator", m.Path, false); !errors.Is(err, ErrPublicationUncertain) {
		t.Fatalf("restore: %v", err)
	}
	expireStage(t, root, m)
	sweepStage(t, svc, false, CleanupReport{Skipped: 1})
	if ok, err := st.Exists(t.Context(), m.StagePath); !ok || err != nil {
		t.Fatal("uncertain stage removed", err)
	}
}

type pausedRetryStore struct {
	*local.LocalStorage
	started, resume chan struct{}
}

func (st pausedRetryStore) WriteGeneration(ctx context.Context, name string, body io.Reader, tag string) error {
	if name == "/tenants/acme/docs/restore.txt" {
		close(st.started)
		select {
		case <-st.resume:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return st.LocalStorage.WriteGeneration(ctx, name, body, tag)
}

func TestRetryPublicationAllowsUnrelatedWork(t *testing.T) {
	st := pausedRetryStore{local.New(t.TempDir()), make(chan struct{}), make(chan struct{})}
	svc := recordingService(st)
	clean := svc.scanner
	svc.scanner = alwaysFailScanner{}
	m := quarantineForRestore(t, svc, "payload")
	svc.scanner = clean
	id := svc.ListScanDLQ(false)[0].ID
	ctx, cancel := context.WithTimeout(actorContext(t), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := svc.RetryScanDLQ(ctx, id); done <- err }()
	select {
	case <-st.started:
	case err := <-done:
		t.Fatalf("retry exited early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	progress := make(chan error, 1)
	go func() {
		if len(svc.ListScanDLQ(false)) != 1 {
			progress <- errors.New("retry resolved before publication")
			return
		}
		_, err := svc.Upload(ctx, "/tenants/acme/docs/unrelated.txt", []byte("other"))
		progress <- err
	}()
	select {
	case err := <-progress:
		if err != nil {
			t.Error(err)
		}
	case <-ctx.Done():
		t.Error("unrelated work stalled behind retry")
	}
	close(st.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := svc.metadata[m.Path]; got.ScanStatus != ports.MalwareStatusClean || got.CleanupPending {
		t.Fatalf("retry metadata: %+v", got)
	}
}

// The concrete logger uses Go's standard logger. These tests are deliberately
// non-parallel; restore the global writer, flags and prefix after each case.
func captureRecoveryLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	writer, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&output)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(writer)
		log.SetFlags(flags)
		log.SetPrefix(prefix)
	})
	return &output
}

type recoveryLogEntry struct {
	Level       string `json:"level"`
	Message     string `json:"message"`
	TenantID    string `json:"tenant_id"`
	OperationID string `json:"operation_id"`
	Attempt     int    `json:"attempt"`
	Deleted     *bool  `json:"deleted"`
}

func recoveryLogEntries(t *testing.T, output *bytes.Buffer) []recoveryLogEntry {
	t.Helper()
	var events []recoveryLogEntry
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		var event recoveryLogEntry
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("invalid log entry: %v", err)
		}
		events = append(events, event)
	}
	return events
}

// Keep the real stage lease and generation checks. Abort the removal after
// the callback has persisted its attempt, before the adapter unlinks bytes.
type cleanupAttemptFault struct {
	*local.LocalStorage
}

type cleanupAttemptFaultLease struct {
	storage.StageLease
}

func (f *cleanupAttemptFault) ClaimStage(ctx context.Context, stage string) (storage.StageLease, []byte, error) {
	lease, raw, err := f.LocalStorage.ClaimStage(ctx, stage)
	if err != nil {
		return nil, nil, err
	}
	return &cleanupAttemptFaultLease{lease}, raw, nil
}

func (l *cleanupAttemptFaultLease) DiscardExpired(ctx context.Context, id storage.PublicationIdentity, cutoff time.Time, record func() error) error {
	return l.StageLease.DiscardExpired(ctx, id, cutoff, func() error {
		if err := record(); err != nil {
			return err
		}
		return context.Canceled
	})
}

func TestStageOwnerCleanupEventSemantics(t *testing.T) {
	for _, tc := range []struct {
		name       string
		fail       bool
		deny       bool
		pending    bool
		disableLog bool
	}{
		{name: "deleted"},
		{name: "failed", fail: true},
		{name: "denied", deny: true},
		{name: "pending", pending: true},
		{name: "nil-logger", disableLog: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			svc := stageService(t, root)
			var m UploadMetadata
			if tc.pending {
				svc.scanner = alwaysFailScanner{}
				m = quarantineForRestore(t, svc, "payload")
			} else {
				m = infectedStage(t, svc)
			}
			expireStage(t, root, m)
			if tc.fail {
				f := &cleanupAttemptFault{local.New(root)}
				svc.st = f
				svc.ConfigurePublicationRecovery()
			}
			if tc.deny {
				if err := svc.SetGovernancePolicy(GovernancePolicy{
					PathHolds: []string{m.Path},
					Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60},
				}); err != nil {
					t.Fatal(err)
				}
			}
			logs := captureRecoveryLogs(t)
			if !tc.disableLog {
				svc.log = logger.New("info")
			}
			deleted := !tc.fail && !tc.deny && !tc.pending
			if got := svc.discardTerminalStage(t.Context(), m.StagePath, time.Now().UTC()); got != deleted {
				t.Fatalf("cleanup outcome: got %t want %t", got, deleted)
			}
			assertRestartCopy(t, svc.st, m.StagePath, !deleted)
			if !deleted {
				owner, err := stageService(t, root).claimStage(t.Context(), m.StagePath)
				if err != nil {
					t.Fatal(err)
				}
				wantAttempts := 0
				if tc.fail {
					wantAttempts = 1
				}
				if owner.CleanupAttempts != wantAttempts || len(owner.RecentAttempts) != wantAttempts {
					owner.release()
					t.Fatalf("cleanup attempt not persisted correctly: %+v", owner.stageOwner)
				}
				owner.release()
			}
			var cleanupEvents []recoveryLogEntry
			for _, event := range recoveryLogEntries(t, logs) {
				if event.Message == "upload.stage.cleanup" {
					cleanupEvents = append(cleanupEvents, event)
				}
			}
			wantEvents := 1
			if tc.deny || tc.pending || tc.disableLog {
				wantEvents = 0
			}
			if len(cleanupEvents) != wantEvents {
				t.Fatalf("cleanup event count: got %d want %d", len(cleanupEvents), wantEvents)
			}
			if wantEvents != 0 {
				event := cleanupEvents[0]
				if event.Level != "info" || event.TenantID != m.TenantID || event.OperationID != m.OperationID ||
					event.Attempt != 1 || event.Deleted == nil || *event.Deleted != deleted {
					t.Fatalf("cleanup event fields: %+v want deleted=%t", event, deleted)
				}
			}
		})
	}
}
