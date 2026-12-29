package services

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

func stageService(t *testing.T, root string) *UploadService {
	t.Helper()
	svc := recordingService(local.New(root))
	svc.policy.ScanRetryAttempts = 1
	if err := svc.SetGovernancePolicy(GovernancePolicy{Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60}}); err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestStageOwnerAfterRestart(t *testing.T) {
	for _, terminal := range []string{"infected", "resolved"} {
		t.Run(terminal, func(t *testing.T) {
			root := t.TempDir()
			svc := stageService(t, root)
			var m UploadMetadata
			if terminal == "infected" {
				m = infectedStage(t, svc)
			} else {
				svc.scanner = alwaysFailScanner{}
				m = quarantineForRestore(t, svc, "payload")
				if ok, err := svc.ResolveScanDLQ(t.Context(), "operator", svc.ListScanDLQ(false)[0].ID); err != nil || !ok {
					t.Fatal("resolve", err)
				}
			}
			expireStage(t, root, m)
			restarted := stageService(t, root)
			stages, err := restarted.InspectStages(t.Context(), m.Path)
			if err != nil || len(stages) != 1 || stages[0].State != terminal || stages[0].Operation != m.OperationID || stages[0].Digest != m.Checksum {
				t.Fatalf("inventory: %+v %v", stages, err)
			}
			sweepStage(t, restarted, terminal == "resolved", CleanupReport{Deleted: 1})
			sweepStage(t, svc, false, CleanupReport{})
		})
	}
}

func TestStageOwnerInterruptedScan(t *testing.T) {
	const variable = "FSM_TEST_INTERRUPTED_STAGE_ROOT"
	if root := os.Getenv(variable); root != "" {
		svc := stageService(t, root)
		svc.scanner = contentScanFunc(func(context.Context, string, io.Reader) (ports.MalwareScanResult, error) {
			os.Exit(crashExit)
			return ports.MalwareScanResult{}, nil
		})
		_, err := svc.UploadStream(actorContext(t), receiptPath, strings.NewReader("payload"), replayKey)
		t.Fatalf("scanner did not interrupt: %v", err)
	}
	root := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestStageOwnerInterruptedScan$")
	tmp := t.TempDir()
	cmd.Env = append(os.Environ(), variable+"="+root, "TMPDIR="+tmp)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
		t.Fatalf("child: %s %v", out, err)
	}
	if files, err := filepath.Glob(filepath.Join(tmp, "fsm-scan-*")); err != nil || len(files) != 0 {
		t.Fatalf("leaked scan snapshots: %v %v", files, err)
	}
	svc := stageService(t, root)
	items, err := svc.InspectStages(t.Context(), receiptPath)
	if err != nil || len(items) != 1 || items[0].State != stagePending {
		t.Fatalf("pending stage: %+v %v", items, err)
	}
	req := ReconciliationRequest{Actor: "operator", Target: receiptPath, Operation: items[0].Operation}
	m := UploadMetadata{StagePath: "/quarantine/acme/" + req.Operation + "-receipt.txt"}
	expireStage(t, root, m)
	sweepStage(t, svc, false, CleanupReport{Skipped: 1})
	if err := svc.AbandonStage(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	assertRestartCopy(t, svc.st, m.StagePath, true)
	sweepStage(t, stageService(t, root), true, CleanupReport{Deleted: 1})
	assertRestartCopy(t, svc.st, receiptPath, false)
}

func TestStageOwnerPinsAcrossReplicas(t *testing.T) {
	root := t.TempDir()
	svc, peer := stageService(t, root), stageService(t, root)
	m := infectedStage(t, svc)
	expireStage(t, root, m)
	svc.scanner = contentScanFunc(func(context.Context, string, io.Reader) (ports.MalwareScanResult, error) {
		sweepStage(t, peer, true, CleanupReport{Skipped: 1})
		return ports.MalwareScanResult{Status: ports.MalwareStatusInfected}, nil
	})
	if _, err := svc.RestoreQuarantinedObject(t.Context(), "operator", m.Path, false); err == nil {
		t.Fatal("restored infected stage")
	}
	var wg sync.WaitGroup
	results := make(chan CleanupReport, 2)
	for _, replica := range []*UploadService{svc, peer} {
		wg.Go(func() {
			report, err := replica.CleanupQuarantine(t.Context(), time.Minute)
			if err != nil {
				t.Error(err)
			}
			results <- report
		})
	}
	wg.Wait()
	if (<-results).Deleted+(<-results).Deleted != 1 {
		t.Fatal("expected one removal")
	}
}

func TestStageOwnerRejectsStaleAction(t *testing.T) {
	root := t.TempDir()
	svc, peer := stageService(t, root), stageService(t, root)
	svc.scanner = alwaysFailScanner{}
	m := quarantineForRestore(t, svc, "payload")
	req := reconciliationRequest(m)
	req.Target = secondTenantPath
	if err := peer.AbandonStage(t.Context(), req); err == nil {
		t.Fatal("wrong tenant")
	}
	req.Target = m.Path
	svc.scanner = contentScanFunc(func(context.Context, string, io.Reader) (ports.MalwareScanResult, error) {
		if err := peer.AbandonStage(t.Context(), req); err == nil {
			t.Fatal("abandoned active retry")
		}
		return ports.MalwareScanResult{}, errors.New("scanner unavailable")
	})
	id := svc.ListScanDLQ(false)[0].ID
	if _, err := svc.RetryScanDLQ(actorContext(t), id); err == nil {
		t.Fatal("retry unexpectedly published")
	}
	if err := peer.AbandonStage(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}
	if _, err := svc.RetryScanDLQ(actorContext(t), id); err == nil {
		t.Fatal("retry bypassed abandonment")
	}
	if _, err := svc.RestoreQuarantinedObject(t.Context(), "admin", m.Path, false); err == nil {
		t.Fatal("restore bypassed abandonment")
	}
	assertRestartCopy(t, svc.st, m.Path, false)
}

func TestStageOwnerPreservesDisputedCopies(t *testing.T) {
	for _, reason := range []string{"altered", "corrupt", "policy", "drift", "successor"} {
		t.Run(reason, func(t *testing.T) {
			root := t.TempDir()
			svc := stageService(t, root)
			m := infectedStage(t, svc)
			restarted := stageService(t, root)
			name := filepath.Join(root, m.StagePath)
			var err error
			switch reason {
			case "altered":
				err = os.WriteFile(name, []byte("changed"), 0o600)
			case "corrupt":
				err = unix.Setxattr(name, "user.fsm.stage-owner", []byte("invalid"), 0)
			case "policy":
				err = restarted.SetGovernancePolicy(GovernancePolicy{PathHolds: []string{m.Path}})
			case "drift":
				restarted.SetGovernanceSource(GovernancePolicy{}, "changed")
				restarted.CheckGovernanceDrift("operator")
			case "successor":
				err = svc.st.AtomicWrite(t.Context(), m.StagePath, strings.NewReader("payload"))
			}
			if err != nil {
				t.Fatal(err)
			}
			expireStage(t, root, m)
			sweepStage(t, restarted, false, CleanupReport{Skipped: 1})
			if exists, err := svc.st.Exists(t.Context(), m.StagePath); err != nil || !exists {
				t.Fatal("lost disputed stage", err)
			}
		})
	}
}

func TestStageOwnerNeverOverridesIntent(t *testing.T) {
	st, r := pendingIntent(t, 2)
	svc := recordingService(st)
	if err := svc.AbandonStage(t.Context(), reconciliationRequest(r.Meta)); !errors.Is(err, ErrPublicationUncertain) {
		t.Fatalf("intent bypassed: %v", err)
	}
	assertRestartCopy(t, st, r.Meta.StagePath, true)
}

func TestStageOwnerRecordsFailedRemoval(t *testing.T) {
	root := t.TempDir()
	svc := stageService(t, root)
	m := infectedStage(t, svc)
	expireStage(t, root, m)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	err = owner.lease.DiscardExpired(t.Context(), owner.identity(), time.Now(), func() error {
		if err := owner.recordAttempt(); err != nil {
			return err
		}
		return context.Canceled
	})
	owner.release()
	if !errors.Is(err, context.Canceled) {
		t.Fatal("unexpected removal", err)
	}
	restarted := stageService(t, root)
	items, err := restarted.InspectStages(t.Context(), m.Path)
	if err != nil || len(items) != 1 || items[0].CleanupAttempts != 1 || len(items[0].RecentAttempts) != 1 {
		t.Fatalf("lost attempt: %+v %v", items, err)
	}
	assertRestartCopy(t, svc.st, m.StagePath, true)
	sweepStage(t, restarted, false, CleanupReport{Deleted: 1})
}

func TestStageOwnerRechecksAgeAndInode(t *testing.T) {
	root := t.TempDir()
	svc := stageService(t, root)
	m := infectedStage(t, svc)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	unexpected := func() error { t.Fatal("unsafe removal"); return nil }
	if err := owner.lease.DiscardExpired(t.Context(), owner.identity(), time.Now().Add(-time.Hour), unexpected); err == nil {
		t.Fatal("fresh stage expired")
	}
	if err := svc.publications.WriteGeneration(t.Context(), m.StagePath, strings.NewReader("payload"), "stage:"+m.OperationID); err != nil {
		t.Fatal(err)
	}
	expireStage(t, root, m)
	if err := owner.lease.DiscardExpired(t.Context(), owner.identity(), time.Now(), unexpected); err == nil {
		t.Fatal("removed replacement")
	}
	assertRestartCopy(t, svc.st, m.StagePath, true)
}

func TestResolveScanDLQAfterAbandonment(t *testing.T) {
	for _, state := range []string{"abandoned", "retired"} {
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			svc, peer := stageService(t, root), stageService(t, root)
			svc.scanner = alwaysFailScanner{}
			m := quarantineForRestore(t, svc, "payload")
			id := svc.ListScanDLQ(false)[0].ID
			if err := peer.AbandonStage(t.Context(), reconciliationRequest(m)); err != nil {
				t.Fatal(err)
			}
			before := readAbandonedOwner(t, svc, m)
			if state == "retired" {
				expireStage(t, root, m)
				sweepStage(t, peer, false, CleanupReport{Deleted: 1})
			}
			checkDLQAcknowledgment(t, svc, id)
			if state == "retired" {
				assertRestartCopy(t, svc.st, m.StagePath, false)
			} else if after := readAbandonedOwner(t, svc, m); after.ResolvedBy != before.ResolvedBy || !after.ResolvedAt.Equal(before.ResolvedAt) {
				t.Fatal("abandonment decision changed")
			}
			assertRestartCopy(t, svc.st, m.Path, false)
		})
	}
}

func checkDLQAcknowledgment(t *testing.T, svc *UploadService, id string) {
	t.Helper()
	for range 2 {
		if ok, err := svc.ResolveScanDLQ(t.Context(), "reviewer", id); err != nil || !ok {
			t.Fatalf("resolve: %v, %v", ok, err)
		}
	}
	entries := svc.ListScanDLQ(true)
	if len(svc.ListScanDLQ(false)) != 0 || len(entries) != 1 || !entries[0].Resolved || entries[0].ResolvedAt.IsZero() {
		t.Fatal("expected a single acknowledged entry")
	}
	if _, err := svc.RetryScanDLQ(actorContext(t), id); err == nil {
		t.Fatal("acknowledged entry allowed retry")
	}
}

func TestResolveScanDLQRejectsBusyStage(t *testing.T) {
	svc := stageService(t, t.TempDir())
	svc.scanner = alwaysFailScanner{}
	m := quarantineForRestore(t, svc, "payload")
	id := svc.ListScanDLQ(false)[0].ID
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	if ok, err := svc.ResolveScanDLQ(t.Context(), "reviewer", id); err == nil || ok || len(svc.ListScanDLQ(false)) != 1 {
		t.Fatal("busy stage must remain unresolved")
	}
}

func readAbandonedOwner(t *testing.T, svc *UploadService, m UploadMetadata) stageOwner {
	t.Helper()
	o, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer o.release()
	if o.State != stageAbandoned {
		t.Fatalf("stage state %q", o.State)
	}
	return o.stageOwner
}
