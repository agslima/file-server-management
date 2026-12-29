package services

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const sessionPath = "/tenants/acme/docs/resume"

func startSession(t *testing.T, svc *UploadService, target, key, actor string) string {
	t.Helper()
	id, err := svc.StartResumableUploadForActor(target, key, actor)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSessionExpiryReclaimsLostInitiations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewUploadService(nil, nil, UploadPolicy{StageLimits: storage.StageLimits{TenantBytes: 4, VolumeBytes: 4, TenantCount: 1, VolumeCount: 2}})
		lost := startSession(t, svc, sessionPath, "", "alice")
		const other = "/tenants/beta/docs/report"
		keyed := startSession(t, svc, other, "init", "bob")
		if err := svc.UploadChunk(keyed, 0, []byte("data")); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{sessionPath, "/tenants/gamma/docs/report"} {
			if _, err := svc.StartResumableUploadForActor(target, "", "carol"); !errors.Is(err, storage.ErrStageCapacity) {
				t.Fatalf("expected capacity denial: %v", err)
			}
		}
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		// No new request should be needed to reclaim an abandoned buffer.
		if len(svc.resumable) != 0 || len(svc.initIdempotency) != 0 || len(svc.buffers) != 0 || svc.bufferTotal != (bufferUsage{}) {
			t.Fatal("expired sessions retained capacity or initiation records")
		}
		if err := svc.UploadChunk(lost, 0, []byte("x")); err == nil {
			t.Fatal("expired session accepted a chunk")
		}
		if _, err := svc.FinalizeResumableUpload(WithPublicationActor(t.Context(), "bob"), keyed, ""); err == nil {
			t.Fatal("expired session allowed completion")
		}
		startSession(t, svc, sessionPath, "", "carol")
		fresh := startSession(t, svc, other, "init", "bob")
		if fresh == keyed {
			t.Fatal("expired initiation replayed")
		}
		if err := svc.UploadChunk(fresh, 0, []byte("data")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSessionExpiryRequiresProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewUploadService(nil, nil, UploadPolicy{})
		active := startSession(t, svc, sessionPath, "active", "alice")
		idle := startSession(t, svc, sessionPath, "idle", "alice")
		time.Sleep(20 * time.Minute)
		if err := svc.UploadChunk(active, 0, []byte("ok")); err != nil {
			t.Fatal(err)
		}
		if err := svc.UploadChunk(idle, 0, nil); err != nil {
			t.Fatal(err)
		}
		if err := svc.UploadChunk(idle, 1, []byte("x")); err == nil {
			t.Fatal("accepted wrong offset")
		}
		if got := startSession(t, svc, sessionPath, "idle", "alice"); got != idle {
			t.Fatal("live initiation was not replayed")
		}
		time.Sleep(10 * time.Minute)
		if _, err := svc.ResolveResumablePath(actorContext(t), idle, ""); err == nil {
			t.Fatal("non-progress extended session")
		}
		if got := startSession(t, svc, sessionPath, "active", "alice"); got != active {
			t.Fatal("active session expired")
		}
		if err := svc.UploadChunk(active, 2, []byte("!")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Minute)
		synctest.Wait()
		if svc.bufferTotal != (bufferUsage{}) {
			t.Fatal("refreshed session never expired")
		}
	})
}

func TestSessionExpiryDuringCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resume := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(resume) }) }
		defer release()
		scanner := contentScanFunc(func(_ context.Context, _ string, body io.Reader) (ports.MalwareScanResult, error) {
			<-resume
			_, err := io.Copy(io.Discard, body)
			return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, err
		})
		svc := NewUploadService(local.New(t.TempDir()), scanner, UploadPolicy{RequireCleanScan: true, RequestTimeout: time.Hour})
		id := startSession(t, svc, sessionPath, "init", "alice")
		if err := svc.UploadChunk(id, 0, []byte("data")); err != nil {
			t.Fatal(err)
		}
		startSession(t, svc, sessionPath, "abandoned", "alice")
		done := make(chan error, 1)
		ctx := actorContext(t)
		go func() { _, err := svc.FinalizeResumableUpload(ctx, id, "finish"); done <- err }()
		synctest.Wait()
		time.Sleep(31 * time.Minute)
		synctest.Wait()
		if svc.bufferTotal != (bufferUsage{Bytes: 4, Sessions: 1}) || svc.buffers["acme"] != svc.bufferTotal {
			t.Fatalf("in-flight usage: %+v", svc.bufferTotal)
		}
		if got := startSession(t, svc, sessionPath, "init", "alice"); got != id {
			t.Fatal("lost in-flight initiation")
		}
		release()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		time.Sleep(31 * time.Minute)
		synctest.Wait()
		if svc.bufferTotal != (bufferUsage{}) || len(svc.buffers) != 0 {
			t.Fatal("incorrect charge after completion")
		}
		meta, err := svc.FinalizeResumableUpload(actorContext(t), id, "finish")
		if err != nil || !meta.Replayed {
			t.Fatalf("completion replay: %+v %v", meta, err)
		}
	})
}
