package services

import (
	"bytes"
	"context"
	"errors"
	"testing"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// Return an error after the new record becomes visible. This models the
// service-facing result of a failed sync, not a physical disk failure.
var errDecisionSync = errors.New("injected decision persistence failure")

type decisionFaultStore struct{ *retirementFault }

type decisionFaultJournal struct{ storage.Receipts }

func (j decisionFaultJournal) Replace(key string, data []byte) error {
	if err := j.Receipts.Replace(key, data); err != nil {
		return err
	}
	return errDecisionSync
}

func (s decisionFaultStore) WithReceipts(ctx context.Context, fn func(storage.Receipts) error) error {
	return s.retirementFault.WithReceipts(ctx, func(j storage.Receipts) error {
		return fn(decisionFaultJournal{j})
	})
}

type decisionFaultLease struct{ storage.StageLease }

func (l decisionFaultLease) SaveOwner(raw []byte) error {
	if err := l.StageLease.SaveOwner(raw); err != nil {
		return err
	}
	return errDecisionSync
}

func (s decisionFaultStore) ClaimStage(ctx context.Context, path string) (storage.StageLease, []byte, error) {
	lease, raw, err := s.retirementFault.ClaimStage(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	return decisionFaultLease{lease}, raw, nil
}

func TestReconciliationDecisionPersistence(t *testing.T) {
	for _, tc := range []struct {
		action, resolution string
		failAt             int
	}{
		{"confirm", ConfirmedPublication, 3},
		{"close_unpublished", ClosedUnpublished, 2},
	} {
		t.Run(tc.action, func(t *testing.T) {
			ctx := actorContext(t)
			st, intent := pendingIntent(t, tc.failAt)
			req := reconciliationRequest(intent.Meta)
			writes := st.writes.Load()
			fail := func() {
				t.Helper()
				got, err := recordingService(decisionFaultStore{st}).ReconcilePublication(ctx, req, tc.action)
				if !errors.Is(err, errDecisionSync) || got != (ReconciliationResult{}) {
					t.Fatalf("acknowledged uncertain decision: %+v %v", got, err)
				}
			}
			fail()
			visible := loadIntent(t, st)
			if visible.Resolution != tc.resolution || visible.ResolvedAt.IsZero() || visible.ResolvedBy != req.Actor || visible.ResolutionCorrelation != req.CorrelationID {
				t.Fatalf("expected visible original decision: %+v", visible)
			}
			req.Actor, req.CorrelationID = "peer", "retry"
			fail()
			faulty := recordingService(decisionFaultStore{st})
			if tc.action == "confirm" {
				if _, err := faulty.UploadStream(ctx, req.Target, nil, replayKey); !errors.Is(err, errDecisionSync) {
					t.Fatal("upload replay acknowledged uncertain confirmation", err)
				}
				if _, err := faulty.RetryRetirement(ctx, req.Actor, req.Target, req.Operation); !errors.Is(err, errDecisionSync) {
					t.Fatal("retirement acknowledged uncertain confirmation", err)
				}
			} else if _, err := faulty.ReconcilePublication(ctx, req, "retire_unpublished"); !errors.Is(err, errDecisionSync) {
				t.Fatal("retirement acknowledged uncertain closure", err)
			}
			before := st.saves.Load()
			got, err := recordingService(st).ReconcilePublication(ctx, req, tc.action)
			if err != nil || got.Operation != req.Operation || got.Resolution != tc.resolution || !got.CleanupPending {
				t.Fatalf("retry: %+v %v", got, err)
			}
			if st.saves.Load() != before+1 || loadIntent(t, st) != visible || st.writes.Load() != writes || st.removals.Load() != 0 {
				t.Fatal("retry skipped persistence, changed identity or repeated a storage effect")
			}
			assertRestartCopy(t, st, intent.Meta.StagePath, true)
			assertRestartCopy(t, st, intent.Meta.Path, tc.action == "confirm")
		})
	}
}

func TestReconciliationOwnerPersistence(t *testing.T) {
	for _, state := range []string{stageResolved, stageAbandoned} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			svc := stageService(t, root)
			svc.scanner = alwaysFailScanner{}
			m := quarantineForRestore(t, svc, "payload")
			id := svc.ListScanDLQ(false)[0].ID
			req := reconciliationRequest(m)
			read := func() []byte {
				t.Helper()
				lease, raw, err := local.New(root).ClaimStage(ctx, m.StagePath)
				if err != nil {
					t.Fatal(err)
				}
				if err := lease.Close(); err != nil {
					t.Fatal(err)
				}
				return raw
			}
			decide := func(fail bool) error {
				t.Helper()
				st := local.New(root)
				svc.publications = st
				if fail {
					svc.publications = decisionFaultStore{&retirementFault{LocalStorage: st}}
				}
				if state == stageAbandoned {
					return svc.AbandonStage(ctx, req)
				}
				ok, err := svc.ResolveScanDLQ(ctx, req.Actor, id)
				if ok != (err == nil) {
					t.Fatalf("resolution returned %t, %v", ok, err)
				}
				return err
			}
			if err := decide(true); !errors.Is(err, errDecisionSync) {
				t.Fatal("initial decision", err)
			}
			visible := read()
			req.Actor = "peer"
			if err := decide(true); !errors.Is(err, errDecisionSync) || len(svc.ListScanDLQ(false)) != 1 {
				t.Fatal("acknowledged uncertain stage", err)
			}
			if err := decide(false); err != nil {
				t.Fatal(err)
			}
			stages, err := stageService(t, root).InspectStages(ctx, m.Path)
			if err != nil || len(stages) != 1 || stages[0].State != state || stages[0].Operation != req.Operation || !bytes.Equal(visible, read()) {
				t.Fatalf("changed owner or operation: %+v %v", stages, err)
			}
			assertRestartCopy(t, local.New(root), m.StagePath, true)
			assertRestartCopy(t, local.New(root), m.Path, false)
		})
	}
}
