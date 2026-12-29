package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type staticScanner struct {
	result ports.MalwareScanResult
}

func (s staticScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return s.result, nil
}

func TestUploadScanGateDirtyPreventsPromotion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := services.NewUploadService(st, staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "stub-av", Detail: "signature matched"}}, services.UploadPolicy{
		MaxObjectSizeBytes: 1024,
		TenantQuotaBytes:   10 * 1024,
		RequestTimeout:     2 * time.Second,
		RequireCleanScan:   true,
	})

	limits := storage.DefaultStageLimits()
	limits.TenantCount = 1
	st.ConfigureStageLimits(limits)
	targetPath := "/tenants/acme/docs/eicar.txt"
	meta, err := svc.UploadStream(ctx, targetPath, bytes.NewReader([]byte("eicar-test-content")), "dirty-case")
	if err == nil {
		t.Fatal("expected dirty scanner result to block promotion")
	}
	if !strings.Contains(err.Error(), "malware scan gate blocked commit") {
		t.Fatalf("expected malware scan gate error, got %v", err)
	}

	if meta.StagePath == "" {
		t.Fatal("expected stage path to be captured")
	}

	finalExists, err := st.Exists(ctx, targetPath)
	if err != nil {
		t.Fatalf("check final exists: %v", err)
	}
	if finalExists {
		t.Fatalf("expected final path %q to not exist when scan is dirty", targetPath)
	}

	stageExists, err := st.Exists(ctx, meta.StagePath)
	if err != nil {
		t.Fatalf("check stage exists: %v", err)
	}
	if _, err := svc.Upload(ctx, targetPath, []byte("retry")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatalf("retained stage must consume capacity: %v", err)
	}
	if !stageExists {
		t.Fatalf("expected quarantined stage path %q to remain for dirty scan", meta.StagePath)
	}
}

func TestUploadScanGateCleanPromotesObject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := services.NewUploadService(st, staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "stub-av", Detail: "clean"}}, services.UploadPolicy{
		MaxObjectSizeBytes: 1024,
		TenantQuotaBytes:   10 * 1024,
		RequestTimeout:     2 * time.Second,
		RequireCleanScan:   true,
	})

	targetPath := "/tenants/acme/docs/clean.txt"
	payload := []byte("clean-content")
	meta, err := svc.UploadStream(ctx, targetPath, bytes.NewReader(payload), "clean-case")
	if err != nil {
		t.Fatalf("expected clean scan to allow promotion, got %v", err)
	}

	finalExists, err := st.Exists(ctx, targetPath)
	if err != nil {
		t.Fatalf("check final exists: %v", err)
	}
	if !finalExists {
		t.Fatalf("expected final path %q to exist for clean scan", targetPath)
	}

	stageExists, err := st.Exists(ctx, meta.StagePath)
	if err != nil {
		t.Fatalf("check stage exists: %v", err)
	}
	if stageExists {
		t.Fatalf("expected stage path %q to be removed after clean promote", meta.StagePath)
	}

	r, err := st.Open(ctx, targetPath)
	if err != nil {
		t.Fatalf("open promoted file: %v", err)
	}
	defer func() { _ = r.Close() }()

	content := new(bytes.Buffer)
	if _, err := content.ReadFrom(r); err != nil {
		t.Fatalf("read promoted file: %v", err)
	}
	if !bytes.Equal(content.Bytes(), payload) {
		t.Fatalf("expected promoted payload %q, got %q", string(payload), content.String())
	}
}

func TestRecoveryDecisionReopen(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	open := func() *services.UploadService {
		svc := services.NewUploadService(localstorage.New(root), staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusUnknown}}, services.UploadPolicy{
			RequireCleanScan: true, ScanRetryAttempts: 1,
		})
		svc.ConfigurePublicationRecovery()
		return svc
	}
	const target = "/tenants/acme/docs/interrupted"
	m, err := open().Upload(ctx, target, []byte("pending"))
	if err == nil || m.StagePath == "" {
		t.Fatal("expected an unpublished stage")
	}
	req := services.ReconciliationRequest{Actor: "operator", Target: target, Operation: m.OperationID}
	for range 2 {
		if err := open().AbandonStage(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if err := open().RebindStagePolicy(ctx, req); err != nil {
		t.Fatal(err)
	}
	stages, err := open().InspectStages(ctx, target)
	if err != nil || len(stages) != 1 || stages[0].Operation != req.Operation || stages[0].State != "abandoned" || stages[0].CleanupAttempts != 0 {
		t.Fatalf("unexpected stage after replay: %+v %v", stages, err)
	}
	if exists, err := localstorage.New(root).Exists(ctx, target); err != nil || exists {
		t.Fatalf("unexpected publication: %t %v", exists, err)
	}
}
