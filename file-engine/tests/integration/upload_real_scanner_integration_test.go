package integration

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/testutil/clamav"
)

func TestUploadRealScannerIntegrationEmitsMetricsAndLogs(t *testing.T) {
	addr := clamav.StartServer(t)
	origMetrics := observability.DefaultMetrics
	observability.DefaultMetrics = observability.NewMetrics()
	t.Cleanup(func() { observability.DefaultMetrics = origMetrics })

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })

	st := localstorage.New(t.TempDir())
	svc := services.NewUploadServiceWithLogger(
		st,
		adaptersecurity.NewClamAVScanner(addr, time.Second),
		services.UploadPolicy{MaxObjectSizeBytes: 1024, TenantQuotaBytes: 10 * 1024, RequestTimeout: 2 * time.Second, RequireCleanScan: true},
		logger.New("debug"),
	)

	ctx := context.Background()
	if _, err := svc.UploadStream(ctx, "/tenants/acme/docs/clean.txt", bytes.NewReader([]byte("ok")), "clean-real"); err != nil {
		t.Fatalf("clean upload: %v", err)
	}
	if _, err := svc.UploadStream(ctx, "/tenants/acme/docs/eicar.txt", bytes.NewReader([]byte("bad")), "dirty-real"); err == nil {
		t.Fatalf("expected dirty upload to be quarantined")
	}

	snapshot := observability.DefaultMetrics.SnapshotPrometheus()
	if !strings.Contains(snapshot, "fileengine_malware_scan_duration_ms_count 2") {
		t.Fatalf("expected scan duration count metric, got %s", snapshot)
	}
	if !strings.Contains(snapshot, `fileengine_malware_scan_verdict_total{verdict="clean"} 1`) {
		t.Fatalf("expected clean verdict metric, got %s", snapshot)
	}
	if !strings.Contains(snapshot, `fileengine_malware_scan_verdict_total{verdict="infected"} 1`) {
		t.Fatalf("expected infected verdict metric, got %s", snapshot)
	}

	out := logs.String()
	if !strings.Contains(out, "upload.scan.completed") || !strings.Contains(out, `"scan_verdict":"clean"`) || !strings.Contains(out, `"scan_verdict":"infected"`) {
		t.Fatalf("expected scan logs for clean and infected verdicts, got %s", out)
	}
}
