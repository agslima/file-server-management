package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func TestStageCapacityRestart(t *testing.T) {
	root := t.TempDir()
	start := func() *UploadService {
		s := stageService(t, root)
		s.st.(*local.LocalStorage).ConfigureStageLimits(storage.StageLimits{TenantBytes: 14, VolumeBytes: 18, TenantCount: 2, VolumeCount: 4})
		return s
	}
	s := start()
	m := infectedStage(t, s)
	expireStage(t, root, m)
	infectedStage(t, s)
	s = start()
	u, err := s.StageCapacity(t.Context(), m.Path)
	if err != nil || u.TenantCount != 2 || u.TenantBytes != 14 || u.OldestSeconds < 3500 {
		t.Fatal(u, err)
	}
	if _, err := s.Upload(actorContext(t), m.Path, nil); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	const other = "/tenants/other/docs/a"
	if _, err := s.Upload(actorContext(t), other, []byte("12345")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	if _, err := s.Upload(actorContext(t), other, []byte("1234")); err != nil {
		t.Fatal(err)
	}
	sweepStage(t, s, false, CleanupReport{Deleted: 1, Skipped: 1})
	if _, err := s.Upload(actorContext(t), m.Path, []byte("payload")); err != nil {
		t.Fatal(err)
	}
}

func TestSessionCapacity(t *testing.T) {
	s := stageService(t, t.TempDir())
	s.policy.StageLimits = storage.StageLimits{TenantBytes: 4, VolumeBytes: 5, TenantCount: 2, VolumeCount: 4}
	start := func(p string) string {
		id, err := s.StartResumableUpload(p, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := start("/tenants/acme/docs/a")
	b := start("/tenants/acme/docs/b")
	c := start("/tenants/other/docs/c")
	if err := s.UploadChunk(a, 0, []byte("1234")); err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(b, 0, []byte("1")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	if err := s.UploadChunk(c, 0, []byte("12")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	if _, err := s.FinalizeResumableUpload(actorContext(t), a, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(b, 0, []byte("1")); err != nil {
		t.Fatal(err)
	}
}

type blockedRetirement struct{ *local.LocalStorage }

func (*blockedRetirement) RetireGeneration(context.Context, storage.PublicationIdentity) error {
	return context.DeadlineExceeded
}

func TestStageCapacityFailedRetirement(t *testing.T) {
	root := t.TempDir()
	st := local.New(root)
	limits := storage.DefaultStageLimits()
	limits.TenantBytes = 7
	st.ConfigureStageLimits(limits)
	svc := recordingService(&blockedRetirement{st})
	m, err := svc.Upload(actorContext(t), receiptPath, []byte("payload"))
	if err != nil || !m.CleanupPending {
		t.Fatal(m, err)
	}
	next := local.New(root)
	next.ConfigureStageLimits(limits)
	if _, err := recordingService(next).Upload(actorContext(t), receiptPath, []byte("a")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
}

func TestSessionCapacityExpiration(t *testing.T) {
	s := stageService(t, t.TempDir())
	s.policy.StageLimits.VolumeCount = 1
	id, err := s.StartResumableUpload(receiptPath, "init")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(id, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartResumableUpload("/tenants/other/docs/b", ""); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	s.mu.Lock()
	r := s.resumable[id]
	r.ExpiresAt = time.Now()
	s.mu.Unlock()
	next, err := s.StartResumableUpload(receiptPath, "init")
	if err != nil || next == id {
		t.Fatal(next, err)
	}
	if err := s.UploadChunk(id, 4, []byte("x")); err == nil {
		t.Fatal("expired session accepted a chunk")
	}
	if _, err := s.FinalizeResumableUpload(actorContext(t), id, ""); err == nil {
		t.Fatal("expired session completed")
	}
	u, err := s.StageCapacity(t.Context(), receiptPath)
	if err != nil || u.ProcessBuffer != (bufferUsage{Sessions: 1}) || u.TenantBuffer != u.ProcessBuffer {
		t.Fatal(u, err)
	}
	if _, err := s.StageCapacity(t.Context(), "/invalid"); err == nil || err.Error() != "invalid tenant path" {
		t.Fatal(err)
	}
}

func TestSessionCapacityQuotaRetry(t *testing.T) {
	s := stageService(t, t.TempDir())
	ctx := actorContext(t)
	s.governance.Default.QuotaBytes = 1
	id, err := s.StartResumableUpload(receiptPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(id, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinalizeResumableUpload(ctx, id, "finish"); !IsAdmissionThrottle(err) {
		t.Fatal(err)
	}
	if _, err := s.FinalizeResumableUpload(WithPublicationActor(ctx, "other"), id, "finish"); err == nil {
		t.Fatal("retry changed actor")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireSessionsLocked(s.resumable[id].ExpiresAt)
	s.expireSessionsLocked(time.Now())
	if len(s.buffers) != 0 || s.bufferTotal != (bufferUsage{}) {
		t.Fatal(s.buffers, s.bufferTotal)
	}
}

func TestSessionCapacityRateRetryKeepsSealedPayload(t *testing.T) {
	s := stageService(t, t.TempDir())
	ctx := actorContext(t)
	const path = "/tenants/acme/docs/retry.txt"
	const actor = "alice"
	const key = "complete"
	payload := []byte("sealed payload")
	policy := GovernancePolicy{Default: TenantGovernancePolicy{RequestsPerMinute: 1}}
	if err := s.SetGovernancePolicy(policy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Upload(ctx, receiptPath, []byte("consume the rate window")); err != nil {
		t.Fatal(err)
	}
	id, err := s.StartResumableUploadForActor(path, "init", actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(id, 0, payload); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := s.FinalizeResumableUpload(ctx, id, key); !IsAdmissionThrottle(err) || !errors.Is(err, errTenantRate) {
			t.Fatalf("expected retryable rate limit, got %v", err)
		}
	}
	if got, err := s.ResolveResumablePath(ctx, id, key); err != nil || got != path {
		t.Fatalf("sealed path: %q, %v", got, err)
	}
	if err := s.UploadChunk(id, int64(len(payload)), []byte("extra")); !errors.Is(err, ErrSessionSealed) {
		t.Fatalf("expected sealed session, got %v", err)
	}
	want := bufferUsage{Bytes: int64(len(payload)), Sessions: 1}
	if got, err := s.StageCapacity(ctx, path); err != nil || got.ProcessBuffer != want || got.TenantBuffer != want {
		t.Fatalf("sealed buffer should remain charged: %+v, %v", got, err)
	}

	s.mu.Lock()
	window := s.rateByTenant["acme"]
	window.WindowStart = time.Now().Add(-time.Minute)
	s.rateByTenant["acme"] = window
	s.mu.Unlock()

	got, err := s.FinalizeResumableUpload(ctx, id, key)
	if err != nil || got.Path != path || got.Checksum != fmt.Sprintf("%x", sha256.Sum256(payload)) {
		t.Fatalf("retry did not publish the sealed payload: %+v, %v", got, err)
	}
	if capacity, err := s.StageCapacity(ctx, path); err != nil || capacity.ProcessBuffer != (bufferUsage{}) || capacity.TenantBuffer != (bufferUsage{}) {
		t.Fatalf("completion should release the buffer: %+v, %v", capacity, err)
	}
}

func TestSessionCapacityPressureSweep(t *testing.T) {
	s := stageService(t, t.TempDir())
	s.policy.StageLimits.VolumeBytes = 4
	a, err := s.StartResumableUpload(receiptPath, "init")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.StartResumableUpload("/tenants/other/docs/b", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(a, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.resumable[a].ExpiresAt = time.Now()
	s.mu.Unlock()
	if err := s.UploadChunk(b, 0, []byte("next")); err != nil {
		t.Fatal(err)
	}
	u, err := s.StageCapacity(t.Context(), receiptPath)
	if err != nil || u.TenantBuffer != (bufferUsage{}) || u.ProcessBuffer != (bufferUsage{Bytes: 4, Sessions: 1}) {
		t.Fatal(u, err)
	}
}

type failingStageInventory struct{ storage.Storage }

func (failingStageInventory) StageUsage(context.Context, string) (storage.StageUsage, error) {
	return storage.StageUsage{}, context.Canceled
}

func TestStageCapacityUnavailableInventory(t *testing.T) {
	svc := NewUploadService(nil, nil, UploadPolicy{})
	if _, err := svc.StageCapacity(t.Context(), "/tenants/acme/docs/report"); err == nil {
		t.Fatal("missing inventory accepted")
	}
	svc.st = failingStageInventory{}
	if _, err := svc.StageCapacity(t.Context(), "/tenants/acme/docs/report"); !errors.Is(err, context.Canceled) {
		t.Fatalf("inventory error lost: %v", err)
	}
}

func TestAdmissionErrorPreservesNonThrottleFailure(t *testing.T) {
	err := errors.New("storage write failed")
	got := admissionError(err)
	if !errors.Is(got, err) || IsAdmissionThrottle(got) {
		t.Fatalf("storage failure became retryable: %v", got)
	}
}
