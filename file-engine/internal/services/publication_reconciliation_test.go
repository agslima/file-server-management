package services

import (
	"errors"
	"strings"
	"sync"
	"testing"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func reconciliationRequest(m UploadMetadata) ReconciliationRequest {
	return ReconciliationRequest{Target: m.Path, Operation: m.OperationID, Actor: "operator", CorrelationID: "recovery-test"}
}

func verifyReconciliationAfterExit(t *testing.T, svc *UploadService, st *retirementFault, m UploadMetadata, point string) {
	t.Helper()
	ctx := actorContext(t)
	req := reconciliationRequest(m)
	switch point {
	case "claimed":
		for _, action := range []string{"confirm", "close_unpublished", "retire_unpublished"} {
			if _, err := svc.ReconcilePublication(ctx, req, action); err == nil {
				t.Fatalf("%s allowed after write claim without a head", action)
			}
		}
	case "intent":
		result, err := svc.ReconcilePublication(ctx, req, "close_unpublished")
		if err != nil || result.Resolution != ClosedUnpublished || !result.CleanupPending {
			t.Fatalf("close: %+v %v", result, err)
		}
		if _, err := recordingService(st).UploadStream(ctx, m.Path, strings.NewReader("new"), replayKey); !errors.Is(err, ErrPublicationClosed) {
			t.Fatal("closed operation reused", err)
		}
		assertRestartCopy(t, st, m.Path, false)
	case "renamed":
		result, err := svc.ReconcilePublication(ctx, req, "confirm")
		if err != nil || result.Resolution != ConfirmedPublication || !result.CleanupPending {
			t.Fatalf("confirm: %+v %v", result, err)
		}
		assertRestartCopy(t, st, m.Path, true)
	}
	assertRestartCopy(t, st, m.StagePath, true)
	if st.removals.Load() != 0 || st.writes.Load() != 0 {
		t.Fatal("reconciliation mutated storage")
	}
	if point == "renamed" {
		assertRestartReplay(t, ctx, recordingService(st), m.OperationID, false)
		assertRestartCopy(t, st, m.StagePath, false)
	}
}

func pendingIntent(t *testing.T, fail int) (*retirementFault, publicationReceipt) {
	t.Helper()
	st := &retirementFault{LocalStorage: local.New(t.TempDir()), failSave: fail}
	ctx := actorContext(t)
	m, err := recordingService(st).UploadStream(ctx, receiptPath, strings.NewReader("payload"), replayKey)
	if fail == 2 && !errors.Is(err, ErrPublicationUncertain) || fail == 3 && (err != nil || !m.CleanupPending) {
		t.Fatalf("setup: %+v %v", m, err)
	}
	st.failSave = 0
	return st, loadIntent(t, st)
}

func loadIntent(t *testing.T, st storage.PublicationStore) publicationReceipt {
	t.Helper()
	ctx := actorContext(t)
	var saved *publicationReceipt
	err := st.WithReceipts(ctx, func(j storage.Receipts) error {
		var err error
		saved, err = readReceipt(j, requestKeys(ctx, receiptPath, replayKey).current)
		return err
	})
	if err != nil || saved == nil {
		t.Fatalf("receipt: %v", err)
	}
	return *saved
}

func TestReconciliationFencesWriterAndHonorsHolds(t *testing.T) {
	st, r := pendingIntent(t, 2)
	ctx := t.Context()
	svc := recordingService(st)
	req := reconciliationRequest(r.Meta)
	if _, err := svc.ReconcilePublication(ctx, req, "close_unpublished"); err != nil {
		t.Fatal(err)
	}
	if err := recordingService(st).claimPublicationWrite(ctx, &r); err == nil {
		t.Fatal("paused writer resumed after closure")
	}
	if err := svc.SetGovernancePolicy(GovernancePolicy{PathHolds: []string{receiptPath}}); err != nil {
		t.Fatal(err)
	}
	result, err := svc.ReconcilePublication(ctx, req, "retire_unpublished")
	if err != nil || !result.CleanupPending {
		t.Fatalf("hold ignored: %+v %v", result, err)
	}
	assertRestartCopy(t, st, r.Meta.StagePath, true)
	if err := svc.SetGovernancePolicy(GovernancePolicy{}); err != nil {
		t.Fatal(err)
	}
	result, err = svc.ReconcilePublication(ctx, req, "retire_unpublished")
	if err != nil || result.CleanupPending || st.writes.Load() != 0 {
		t.Fatalf("retirement: %+v %v", result, err)
	}
	assertRestartCopy(t, st, r.Meta.StagePath, false)
	b, err := svc.RetirementBacklog(ctx)
	if err != nil || b.Count != 0 {
		t.Fatalf("backlog: %+v %v", b, err)
	}
}

func TestReconciliationRejectsReplacementOrMissingEvidence(t *testing.T) {
	for _, which := range []string{"head", "stage", "missing", "digest"} {
		t.Run(which, func(t *testing.T) {
			st, r := pendingIntent(t, 3)
			ctx := t.Context()
			var err error
			switch which {
			case "head":
				err = st.AtomicWrite(ctx, r.Meta.Path, strings.NewReader("payload"))
			case "stage":
				err = st.AtomicWrite(ctx, r.Meta.StagePath, strings.NewReader("payload"))
			case "missing":
				err = st.Delete(ctx, r.Meta.Path)
			case "digest":
				err = st.WriteGeneration(ctx, r.Meta.Path, strings.NewReader("changed"), "head:"+r.Meta.OperationID)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"confirm", "close_unpublished", "retire_unpublished"} {
				if _, err := recordingService(st).ReconcilePublication(ctx, reconciliationRequest(r.Meta), action); err == nil {
					t.Fatalf("%s accepted %s", action, which)
				}
			}
			if loadIntent(t, st) != r {
				t.Fatal("blocked decision changed receipt")
			}
			assertRestartCopy(t, st, r.Meta.StagePath, true)
		})
	}
}

func TestReconciliationConcurrentConfirmation(t *testing.T) {
	st, r := pendingIntent(t, 3)
	req := reconciliationRequest(r.Meta)
	ctx := t.Context()
	st.failSave = int(st.saves.Load()) + 1
	if _, err := recordingService(st).ReconcilePublication(ctx, req, "confirm"); err == nil || loadIntent(t, st) != r {
		t.Fatal("failed save reported success or changed receipt")
	}
	st.failSave = 0
	before := st.saves.Load()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := recordingService(st).ReconcilePublication(ctx, req, "confirm"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	saved := loadIntent(t, st)
	if saved.ResolvedBy != req.Actor || saved.ResolutionCorrelation != req.CorrelationID || saved.ResolvedAt.IsZero() || saved.Actor != r.Actor || st.saves.Load() != before+5 {
		t.Fatalf("lost attribution or missing durable acknowledgement: %+v saves=%d", saved, st.saves.Load())
	}
	if st.writes.Load() != 1 || st.removals.Load() != 0 {
		t.Fatal("unexpected storage effects")
	}
}
