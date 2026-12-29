package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const secondTenantPath = "/tenants/beta/docs/receipt.txt"

func TestPublicationKeyScopes(t *testing.T) {
	for _, journal := range []bool{false, true} {
		st := &retirementFault{LocalStorage: local.New(t.TempDir())}
		svc := recordingService(st)
		if !journal {
			svc.publications = nil
		}
		requests := []struct{ actor, path string }{
			{"alice", receiptPath}, {"alice", secondTenantPath}, {"bob", receiptPath},
		}
		ids := make([]string, len(requests))
		for i, req := range requests {
			ctx := WithPublicationActor(t.Context(), req.actor)
			m, err := svc.UploadStream(ctx, req.path, strings.NewReader(req.actor), replayKey)
			if err != nil || m.Replayed || m.OperationID == "" {
				t.Fatalf("journal=%v new request %d: %+v %v", journal, i, m, err)
			}
			ids[i] = m.OperationID
		}
		if journal {
			svc = recordingService(st)
		}
		for i, req := range requests {
			ctx := WithPublicationActor(t.Context(), req.actor)
			m, err := svc.UploadStream(ctx, req.path, strings.NewReader("changed"), replayKey)
			if err != nil || !m.Replayed || m.OperationID != ids[i] {
				t.Fatalf("journal=%v replay %d: %+v %v", journal, i, m, err)
			}
		}
		if _, err := svc.UploadStream(actorContext(t), receiptPath+".other", strings.NewReader("new"), replayKey); err == nil {
			t.Fatal("same scope accepted a different path")
		}
	}
}

func TestScopedSessionIndex(t *testing.T) {
	st := local.New(t.TempDir())
	svc := recordingService(st)
	for _, req := range []struct{ actor, path string }{
		{"alice", receiptPath}, {"alice", secondTenantPath}, {"bob", receiptPath},
	} {
		ctx := WithPublicationActor(t.Context(), req.actor)
		id, err := svc.StartResumableUploadForActor(req.path, replayKey, req.actor)
		if err != nil {
			t.Fatal(err)
		}
		other := WithPublicationActor(t.Context(), "other")
		if _, err := svc.ResolveResumablePath(other, id, replayKey); err == nil {
			t.Fatal("another actor resolved an active session")
		}
		if err := svc.UploadChunk(id, 0, []byte("content")); err != nil {
			t.Fatal(err)
		}
		m, err := svc.FinalizeResumableUpload(ctx, id, replayKey)
		if err != nil || m.Path != req.path || m.Replayed {
			t.Fatalf("completion: %+v %v", m, err)
		}
		restarted := recordingService(st)
		if _, err := restarted.ResolveResumablePath(other, id, replayKey); err == nil {
			t.Fatal("another actor resolved a completed session")
		}
		got, err := restarted.FinalizeResumableUpload(ctx, id, replayKey)
		if err != nil || !got.Replayed || got.OperationID != m.OperationID {
			t.Fatalf("restart replay: %+v %v", got, err)
		}
	}
	if _, err := svc.RetirementBacklog(t.Context()); err != nil {
		t.Fatalf("session hints entered retirement inventory: %v", err)
	}
}

func seedLegacyReceipt(t *testing.T, st storage.PublicationStore, session string, confirmed bool) {
	t.Helper()
	now := time.Now().UTC()
	r := publicationReceipt{
		Key: receiptKey(replayKey, ""), Actor: "alice", Session: session, PreparedAt: now,
		Meta: UploadMetadata{
			TenantID: "acme", Path: receiptPath, OperationID: "upl_old",
			StagePath: "/quarantine/acme/upl_old-report", CleanupPending: !confirmed,
		},
	}
	if confirmed {
		r.PublishedAt, r.RetiredAt = now, now
	}
	if err := st.WithReceipts(t.Context(), func(j storage.Receipts) error {
		return r.save(j, r.Key)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyPublicationScope(t *testing.T) {
	for _, confirmed := range []bool{true, false} {
		st := &retirementFault{LocalStorage: local.New(t.TempDir())}
		seedLegacyReceipt(t, st, "", confirmed)
		svc := recordingService(st)
		ctx := actorContext(t)
		for _, req := range []struct{ actor, path string }{{"alice", secondTenantPath}, {"bob", receiptPath + ".other"}} {
			if _, err := svc.UploadStream(WithPublicationActor(ctx, req.actor), req.path, strings.NewReader("new"), replayKey); err != nil {
				t.Fatal(err)
			}
		}
		got, err := recordingService(st).UploadStream(ctx, receiptPath, strings.NewReader("changed"), replayKey)
		if confirmed && (err != nil || !got.Replayed || got.OperationID != "upl_old") {
			t.Fatalf("legacy replay: %+v %v", got, err)
		}
		if !confirmed && !errors.Is(err, ErrPublicationUncertain) {
			t.Fatalf("legacy intent was bypassed: %v", err)
		}
		if st.writes.Load() != 2 {
			t.Fatal("unexpected publication count")
		}
	}
}

func TestLegacySessionReplay(t *testing.T) {
	st := local.New(t.TempDir())
	seedLegacyReceipt(t, st, "original", true)
	svc := recordingService(st)
	if _, err := svc.ResolveResumablePath(WithPublicationActor(t.Context(), "bob"), "original", replayKey); err == nil {
		t.Fatal("legacy path returned to another actor")
	}
	got, err := svc.FinalizeResumableUpload(actorContext(t), "original", replayKey)
	if err != nil || !got.Replayed || got.OperationID != "upl_old" {
		t.Fatalf("legacy session replay: %+v %v", got, err)
	}
}

func TestScopedIntentAcrossInstances(t *testing.T) {
	root := t.TempDir()
	st := pausedRetryStore{local.New(root), make(chan struct{}), make(chan struct{})}
	first := recordingService(st)
	second := recordingService(local.New(root))
	ctx, cancel := context.WithTimeout(actorContext(t), 10*time.Second)
	defer cancel()
	const target = "/tenants/acme/docs/restore.txt"
	done := make(chan error, 1)
	go func() {
		_, err := first.UploadStream(ctx, target, strings.NewReader("first"), replayKey)
		done <- err
	}()
	select {
	case <-st.started:
	case err := <-done:
		t.Fatalf("first writer exited before intent: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := second.UploadStream(ctx, target, strings.NewReader("duplicate"), replayKey); !errors.Is(err, ErrPublicationUncertain) {
		t.Errorf("second writer bypassed pending intent: %v", err)
	}
	if _, err := second.UploadStream(ctx, secondTenantPath, strings.NewReader("independent"), replayKey); err != nil {
		t.Errorf("independent scope blocked: %v", err)
	}
	close(st.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestDanglingSessionIndexDoesNotAuthorizeReplay(t *testing.T) {
	st := &retirementFault{LocalStorage: local.New(t.TempDir()), failSave: 1}
	svc := recordingService(st)
	id, err := svc.StartResumableUploadForActor(receiptPath, "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UploadChunk(id, 0, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	ctx := actorContext(t)
	if _, err := svc.FinalizeResumableUpload(ctx, id, replayKey); err == nil || st.writes.Load() != 0 {
		t.Fatal("failed receipt save allowed publication")
	}
	restarted := recordingService(st)
	if _, err := restarted.ResolveResumablePath(ctx, id, replayKey); err == nil {
		t.Fatal("dangling index resolved without receipt")
	}
	if _, err := restarted.UploadStream(ctx, receiptPath, strings.NewReader("new"), replayKey); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.FinalizeResumableUpload(ctx, id, replayKey); !errors.Is(err, errReceiptMismatch) {
		t.Fatalf("dangling index accepted a different operation: %v", err)
	}
}
