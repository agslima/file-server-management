package services

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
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
