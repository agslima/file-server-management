package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	policy := GovernancePolicy{
		Default:   TenantGovernancePolicy{ObjectLimit: 5},
		Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60},
	}
	reopen := func() *UploadService {
		t.Helper()
		next := stageService(t, root)
		if err := next.SetGovernancePolicy(policy); err != nil {
			t.Fatal(err)
		}
		return next
	}
	restarted := reopen()
	sweepStage(t, restarted, false, CleanupReport{Skipped: 1})
	if err := restarted.RebindStagePolicy(t.Context(), reconciliationRequest(m)); err != nil {
		t.Fatal(err)
	}
	restarted = reopen()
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
	if err := owner.lease.WithUnpublishedStage(t.Context(), owner.identity(), unexpected); err == nil {
		t.Fatal("rebound a replaced inode")
	}
	assertRestartCopy(t, svc.st, m.StagePath, true)
}

func TestStageOwnerUnrelatedPolicy(t *testing.T) {
	for _, lifecycle := range []bool{false, true} {
		root := t.TempDir()
		m := infectedStage(t, stageService(t, root))
		svc := stageService(t, root)
		p := GovernancePolicy{
			Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60},
			Tenants:   map[string]TenantGovernancePolicy{"unrelated": {LegalHold: true}},
			PathHolds: []string{"/tenants/unrelated/docs"},
		}
		if err := svc.SetGovernancePolicy(p); err != nil {
			t.Fatal(err)
		}
		expireStage(t, root, m)
		sweepStage(t, svc, lifecycle, CleanupReport{Deleted: 1})
	}
}

func TestStageOwnerFailedOverwrite(t *testing.T) {
	for _, which := range []string{"older", "same", "replacement"} {
		t.Run(which, func(t *testing.T) {
			root := t.TempDir()
			st := local.New(root)
			svc := stageService(t, root)
			svc.scanner = alwaysFailScanner{}
			m := quarantineForRestore(t, svc, "failed overwrite")
			tag := "head:upl_0123456789abcdef0123456789abcdef"
			if which == "same" {
				tag = "head:" + m.OperationID
			}
			if err := st.WriteGeneration(t.Context(), m.Path, strings.NewReader("payload"), tag); err != nil {
				t.Fatal(err)
			}
			if which == "replacement" {
				if err := st.AtomicWrite(t.Context(), m.StagePath, strings.NewReader("failed overwrite")); err != nil {
					t.Fatal(err)
				}
			}
			peer := stageService(t, root)
			err := peer.AbandonStage(t.Context(), reconciliationRequest(m))
			if which != "older" {
				if err == nil {
					t.Fatal("accepted disputed ownership")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			id := svc.ListScanDLQ(false)[0].ID
			if ok, err := svc.ResolveScanDLQ(t.Context(), "peer", id); !ok || err != nil {
				t.Fatal("could not reconcile durable abandonment", err)
			}
			expireStage(t, root, m)
			sweepStage(t, peer, true, CleanupReport{Deleted: 1})
			assertRestartCopy(t, st, m.Path, true)
		})
	}
}

func TestStageOwnerTerminalDLQ(t *testing.T) {
	for _, action := range []string{"restore", "abandon", "missing"} {
		t.Run(action, func(t *testing.T) {
			ctx := t.Context()
			svc := stageService(t, t.TempDir())
			svc.scanner = alwaysFailScanner{}
			m := quarantineForRestore(t, svc, "payload")
			id := svc.ListScanDLQ(false)[0].ID
			switch action {
			case "restore":
				svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}
				if _, err := svc.RestoreQuarantinedObject(ctx, "admin", m.Path, false); err != nil {
					t.Fatal(err)
				}
			case "abandon":
				if err := svc.AbandonStage(ctx, reconciliationRequest(m)); err != nil {
					t.Fatal(err)
				}
			case "missing":
				if err := svc.st.Delete(ctx, m.StagePath); err != nil {
					t.Fatal(err)
				}
				if ok, err := svc.ResolveScanDLQ(ctx, "admin", id); ok || err == nil || len(svc.ListScanDLQ(false)) != 1 {
					t.Fatal("absence treated as a decision")
				}
				return
			}
			if ok, err := svc.ResolveScanDLQ(ctx, "admin", id); !ok || err != nil || len(svc.ListScanDLQ(false)) != 0 {
				t.Fatal("terminal stage left unresolved", err)
			}
			assertRestartCopy(t, svc.st, m.Path, action == "restore")
		})
	}
}

func TestStageOwnerPolicyRebind(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	svc := stageService(t, root)
	m := infectedStage(t, svc)
	req := reconciliationRequest(m)
	expireStage(t, root, m)
	for _, p := range []GovernancePolicy{
		{PathHolds: []string{m.Path}},
		{Default: TenantGovernancePolicy{RetentionSeconds: 3600}},
	} {
		if err := svc.SetGovernancePolicy(p); err != nil {
			t.Fatal(err)
		}
		if err := svc.RebindStagePolicy(ctx, req); err == nil {
			t.Fatal("rebound protected stage")
		}
	}
	p := GovernancePolicy{
		Lifecycle: LifecyclePolicy{QuarantineTTLSeconds: 60},
		Tenants:   map[string]TenantGovernancePolicy{m.TenantID: {ObjectLimit: 5}},
	}
	if err := svc.SetGovernancePolicy(p); err != nil {
		t.Fatal(err)
	}
	sweepStage(t, svc, true, CleanupReport{Skipped: 1})
	svc.SetGovernanceSource(GovernancePolicy{}, "other")
	svc.CheckGovernanceDrift("operator")
	if err := svc.RebindStagePolicy(ctx, req); err == nil {
		t.Fatal("rebound during drift")
	}
	svc.SetGovernanceSource(p, "reviewed")
	svc.CheckGovernanceDrift("operator")
	if err := svc.RebindStagePolicy(ctx, req); err != nil {
		t.Fatal(err)
	}
	got, err := svc.InspectStages(ctx, m.Path)
	if err != nil || len(got) != 1 || got[0].State != stageInfected || got[0].CleanupAttempts != 0 {
		t.Fatalf("rebind changed stage: %+v %v", got, err)
	}
	sweepStage(t, svc, false, CleanupReport{Deleted: 1})
}

func TestStageOwnerLegacyBinding(t *testing.T) {
	root := t.TempDir()
	svc := stageService(t, root)
	m := infectedStage(t, svc)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	owner.PolicyHash = governancePolicyHash(svc.governance)
	err = owner.persist()
	owner.release()
	if err != nil {
		t.Fatal(err)
	}
	expireStage(t, root, m)
	if err := svc.SetGovernancePolicy(GovernancePolicy{Default: TenantGovernancePolicy{ObjectLimit: 2}}); err != nil {
		t.Fatal(err)
	}
	sweepStage(t, svc, false, CleanupReport{Skipped: 1})
	sweepStage(t, stageService(t, root), false, CleanupReport{Deleted: 1})
}

func TestStageOwnerSamePathIsolation(t *testing.T) {
	ctx := t.Context()
	svc := stageService(t, t.TempDir())
	svc.scanner = alwaysFailScanner{}
	first, err := svc.Upload(ctx, receiptPath, []byte("first"))
	if err == nil {
		t.Fatal("expected first scanner failure")
	}
	second, err := svc.Upload(ctx, receiptPath, []byte("second"))
	if err == nil {
		t.Fatal("expected second scanner failure")
	}
	if first.Path != second.Path || first.StagePath == second.StagePath {
		t.Fatal("expected two stages for the same destination")
	}
	if err := svc.AbandonStage(ctx, reconciliationRequest(first)); err != nil {
		t.Fatal(err)
	}
	left := svc.ListScanDLQ(false)
	if len(left) != 1 || left[0].StagePath != second.StagePath {
		t.Fatalf("wrong DLQ entry resolved: %+v", left)
	}
	if err := svc.RebindStagePolicy(ctx, reconciliationRequest(second)); err == nil {
		t.Fatal("rebound a pending successor")
	}
}

func TestStageOwnerClosureStillRequiresAbsence(t *testing.T) {
	st, r := pendingIntent(t, 2)
	if err := st.AtomicWrite(t.Context(), r.Meta.Path, strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	if _, err := recordingService(st).ReconcilePublication(t.Context(), reconciliationRequest(r.Meta), "close_unpublished"); err == nil {
		t.Fatal("closed an intent despite an existing destination")
	}
	assertRestartCopy(t, st, r.Meta.Path, true)
	assertRestartCopy(t, st, r.Meta.StagePath, true)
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
			if state == "retired" {
				// A peer's deletion leaves no local decision evidence.
				if ok, err := svc.ResolveScanDLQ(t.Context(), "reviewer", id); ok || err == nil || len(svc.ListScanDLQ(false)) != 1 {
					t.Fatal("missing stage acknowledged without decision evidence")
				}
				assertRestartCopy(t, svc.st, m.StagePath, false)
				return
			}
			checkDLQAcknowledgment(t, svc, id)
			if after := readAbandonedOwner(t, svc, m); after.ResolvedBy != before.ResolvedBy || !after.ResolvedAt.Equal(before.ResolvedAt) {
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

func TestStageOwnerRejectsMalformedRecord(t *testing.T) {
	now := time.Now().UTC()
	op := "upl_" + strings.Repeat("a", 32)
	stage := quarantinePrefix + "/acme/" + op + "-receipt.txt"
	owner := stageOwner{
		Meta: UploadMetadata{
			OperationID: op, TenantID: "acme", Path: receiptPath, StagePath: stage,
			Checksum: strings.Repeat("a", 64), Size: 7, CreatedAt: now, RetainUntil: now,
		},
		PolicyHash: "policy", State: stagePending,
	}
	if !owner.valid(stage) {
		t.Fatal("valid owner rejected")
	}
	for _, tc := range []struct {
		name string
		edit func(*stageOwner)
	}{
		{"foreign path", func(o *stageOwner) { o.Meta.Path = "/tenants/other/docs/receipt.txt" }},
		{"invalid operation", func(o *stageOwner) { o.Meta.OperationID = "upl_invalid" }},
		{"bad digest", func(o *stageOwner) { o.Meta.Checksum = "aa" }},
		{"negative size", func(o *stageOwner) { o.Meta.Size = -1 }},
		{"cleanup pending", func(o *stageOwner) { o.Meta.CleanupPending = true }},
		{"missing policy", func(o *stageOwner) { o.PolicyHash = "" }},
		{"pending attempts", func(o *stageOwner) { o.CleanupAttempts = 1 }},
		{"missing resolver", func(o *stageOwner) { o.State = stageResolved; o.ResolvedAt = now }},
		{"missing resolution time", func(o *stageOwner) { o.State = stageAbandoned; o.ResolvedBy = "operator" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := owner
			tc.edit(&bad)
			if bad.valid(stage) {
				t.Fatal("malformed owner accepted")
			}
		})
	}
}

func TestStageOwnerAcceptsHistoryBoundary(t *testing.T) {
	svc := stageService(t, t.TempDir())
	m := infectedStage(t, svc)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	for _, tc := range []struct {
		history, attempts int
		valid             bool
	}{
		{0, 0, true},
		{4, 4, true},
		{5, 5, true},
		{5, 6, true},
		{6, 6, false},
		{5, 4, false},
	} {
		t.Run(fmt.Sprintf("%d-of-%d", tc.history, tc.attempts), func(t *testing.T) {
			record := owner.stageOwner
			record.CleanupAttempts = tc.attempts
			record.RecentAttempts = make([]time.Time, tc.history)
			for i := range record.RecentAttempts {
				record.RecentAttempts[i] = record.Meta.CreatedAt.Add(time.Duration(i+1) * time.Second)
			}
			if got := record.valid(m.StagePath); got != tc.valid {
				t.Fatalf("history boundary: got %t want %t", got, tc.valid)
			}
		})
	}
}

func TestStageOwnerAcceptsEmptyContent(t *testing.T) {
	root := t.TempDir()
	svc := stageService(t, root)
	svc.scanner = scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected}}
	m := quarantineForRestore(t, svc, "")
	want := fmt.Sprintf("%x", sha256.Sum256(nil))
	if m.Size != 0 || m.Checksum != want {
		t.Fatalf("empty stage identity: %+v", m)
	}
	reopened := stageService(t, root)
	owner, err := reopened.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatalf("valid empty owner rejected: %v", err)
	}
	defer owner.release()
	if owner.Meta.Size != 0 || owner.Meta.Checksum != want {
		t.Fatalf("reopened empty stage identity: %+v", owner.Meta)
	}
	bad := owner.stageOwner
	bad.Meta.Size = -1
	if bad.valid(m.StagePath) {
		t.Fatal("negative size accepted")
	}
	bad = owner.stageOwner
	bad.Meta.Checksum = "invalid"
	if bad.valid(m.StagePath) {
		t.Fatal("invalid digest accepted")
	}
	// Validate the actual generation at the lease boundary, not just the
	// digest encoding in stageOwner.valid.
	if err := owner.lease.WithUnpublishedStage(t.Context(), owner.identity(), func() error { return nil }); err != nil {
		t.Fatalf("empty content generation rejected: %v", err)
	}
}

func TestStageOwnerOperationIDValidation(t *testing.T) {
	svc := stageService(t, t.TempDir())
	m := infectedStage(t, svc)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.release()
	for _, tc := range []struct {
		name, operation string
		valid           bool
	}{
		{"valid", "upl_" + strings.Repeat("a", 32), true},
		{"prefix", "bad_" + strings.Repeat("a", 32), false},
		{"missing-prefix", strings.Repeat("a", 32), false},
		{"short", "upl_" + strings.Repeat("a", 31), false},
		{"long", "upl_" + strings.Repeat("a", 33), false},
		{"nonhex", "upl_" + strings.Repeat("z", 32), false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validStageOperation(tc.operation); got != tc.valid {
				t.Fatalf("operation ID validation: got %t want %t", got, tc.valid)
			}
			record := owner.stageOwner
			record.Meta.OperationID = tc.operation
			// Make the stage path match even for malformed IDs, so the
			// owner validation cannot succeed for the wrong reason.
			record.Meta.StagePath = quarantinePrefix + "/acme/" + tc.operation + "-" + filepath.Base(m.Path)
			if got := record.valid(record.Meta.StagePath); got != tc.valid {
				t.Fatalf("matching operation path validation: got %t want %t", got, tc.valid)
			}
		})
	}
}

func TestStageOwnerRetainsRecentCleanupAttempts(t *testing.T) {
	root := t.TempDir()
	svc := stageService(t, root)
	m := infectedStage(t, svc)
	owner, err := svc.claimStage(t.Context(), m.StagePath)
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UTC().Add(-time.Hour)
	for i := range 4 {
		owner.RecentAttempts = append(owner.RecentAttempts, seed.Add(time.Duration(i)*time.Second))
	}
	owner.CleanupAttempts = 4
	if err := owner.persist(); err != nil {
		owner.release()
		t.Fatal(err)
	}
	expected := slices.Clone(owner.RecentAttempts)
	owner.release()
	for attempt := 5; attempt <= 7; attempt++ {
		owner, err := stageService(t, root).claimStage(t.Context(), m.StagePath)
		if err != nil {
			t.Fatal(err)
		}
		before := time.Now().UTC()
		err = owner.recordAttempt()
		after := time.Now().UTC()
		record := owner.stageOwner
		owner.release()
		if err != nil {
			t.Fatal(err)
		}
		if record.CleanupAttempts != attempt || len(record.RecentAttempts) != 5 {
			t.Fatalf("cleanup history boundary: attempts=%d history=%v", record.CleanupAttempts, record.RecentAttempts)
		}
		last := record.RecentAttempts[4]
		if last.Before(before) || last.After(after) {
			t.Fatalf("cleanup timestamp outside attempt: %v", last)
		}
		expected = append(expected, last)
		if len(expected) > 5 {
			expected = expected[1:]
		}
		items, err := stageService(t, root).InspectStages(t.Context(), m.Path)
		if err != nil || len(items) != 1 || items[0].CleanupAttempts != attempt ||
			!slices.EqualFunc(items[0].RecentAttempts, expected, time.Time.Equal) {
			t.Fatalf("persisted cleanup history: got %+v err=%v want %v", items, err, expected)
		}
	}
}
