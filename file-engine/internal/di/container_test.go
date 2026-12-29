package di

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/config"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

func TestBuildTenantResolverUsesPostgresWhenPoolConfigured(t *testing.T) {
	resolver := buildTenantResolver(&pgxpool.Pool{})
	if _, ok := resolver.(*auth.PostgresTenantResolver); !ok {
		t.Fatalf("expected postgres tenant resolver, got %T", resolver)
	}
}

func TestBuildTenantResolverUnavailableWithoutConfig(t *testing.T) {
	for _, raw := range []string{"", " ;invalid; =acme;alice= , ", "alice=acme;alice="} {
		t.Setenv("TENANT_MEMBERSHIPS", raw)
		if resolver := buildTenantResolver(nil); resolver != nil {
			t.Fatalf("expected unavailable membership, got %T", resolver)
		}
	}
}

func TestBuildTenantResolverFallsBackToInMemoryWhenEnvConfigured(t *testing.T) {
	t.Setenv("TENANT_MEMBERSHIPS", "alice=acme,beta")

	resolver := buildTenantResolver(nil)
	inmem, ok := resolver.(*auth.InMemoryTenantResolver)
	if !ok {
		t.Fatalf("expected in-memory tenant resolver, got %T", resolver)
	}

	okHas, err := inmem.UserHasTenant(t.Context(), "alice", "beta")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !okHas {
		t.Fatalf("expected membership to be loaded from TENANT_MEMBERSHIPS")
	}
}

func TestBuildRequiredUploadScanner(t *testing.T) {
	t.Setenv("MALWARE_SCANNER_TLS_CA_FILE", "")
	t.Setenv("MALWARE_SCANNER_TLS_CERT_FILE", "")
	t.Setenv("MALWARE_SCANNER_TLS_KEY_FILE", "")
	for _, tc := range []struct {
		name        string
		policy      string
		scannerType string
		profile     string
		wantStub    bool
		wantError   string
	}{
		{name: "secure_default"},
		{name: "explicit_true", policy: "true"},
		{name: "normalized_true", policy: " TRUE "},
		{name: "explicit_development_stub", policy: "true", scannerType: "stub", profile: "dev", wantStub: true},
		{name: "explicit_test_stub", scannerType: "stub", profile: "test", wantStub: true},
		{name: "false_production", policy: "false", profile: "prod", wantError: "UPLOAD_REQUIRE_CLEAN_SCAN"},
		{name: "false_development", policy: "false", profile: "dev", scannerType: "stub", wantError: "UPLOAD_REQUIRE_CLEAN_SCAN"},
		{name: "malformed_policy", policy: "ture", wantError: "UPLOAD_REQUIRE_CLEAN_SCAN"},
		{name: "numeric_policy", policy: "1", wantError: "UPLOAD_REQUIRE_CLEAN_SCAN"},
		{name: "unsupported_scanner", scannerType: "unknown", wantError: "MALWARE_SCANNER_TYPE"},
		{name: "production_stub", scannerType: "stub", profile: "prod", wantError: "ENV_PROFILE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("UPLOAD_REQUIRE_CLEAN_SCAN", tc.policy)
			t.Setenv("MALWARE_SCANNER_TYPE", tc.scannerType)
			t.Setenv("ENV_PROFILE", tc.profile)
			t.Setenv("MALWARE_SCANNER_ADDR", "")
			t.Setenv("MALWARE_SCANNER_TIMEOUT_MS", "")

			scanner, err := buildRequiredUploadScanner()
			if tc.wantError != "" {
				if err == nil || scanner != nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected %s configuration error and no scanner, got %T, %v", tc.wantError, scanner, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("build required scanner: %v", err)
			}
			assertUploadScannerType(t, scanner, tc.wantStub)
		})
	}
}

func assertUploadScannerType(t *testing.T, scanner ports.MalwareScanner, wantStub bool) {
	t.Helper()
	if wantStub {
		if _, ok := scanner.(*adaptersecurity.MalwareScannerStub); !ok {
			t.Fatalf("expected stub, got %T", scanner)
		}
	} else if _, ok := scanner.(*adaptersecurity.ClamAVScanner); !ok {
		t.Fatalf("expected ClamAV, got %T", scanner)
	}
}

func TestLocalServersReplayPublishedUploadAfterRebuild(t *testing.T) {
	for _, key := range []string{"GOVERNANCE_POLICY_FILE", "GOVERNANCE_POLICY_SOURCE", "AUDIT_IMMUTABLE_SINK_PATH", "UPLOAD_TENANT_QUOTA_BYTES", "UPLOAD_TENANT_OBJECT_LIMIT", "MALWARE_SCANNER_TLS_CA_FILE", "MALWARE_SCANNER_TLS_CERT_FILE", "MALWARE_SCANNER_TLS_KEY_FILE"} {
		t.Setenv(key, "")
	}
	t.Setenv("ENV_PROFILE", "test")
	t.Setenv("MALWARE_SCANNER_TYPE", "stub")
	t.Setenv("UPLOAD_REQUIRE_CLEAN_SCAN", "true")
	t.Setenv("UPLOAD_REQUEST_TIMEOUT_MS", "invalid")
	t.Setenv("UPLOAD_MAX_OBJECT_SIZE_BYTES", "7")
	t.Setenv("TENANT_MEMBERSHIPS", ";invalid;alice=acme")
	cfg := &config.Config{StorageBackend: "local", FileBaseRoot: t.TempDir(), JWTSecret: "test-secret"}
	container := BuildContainer(cfg, logger.New("error"))
	first := container.Servers()
	if first.GRPC.Handler == nil || first.HTTP.UploadAuditor == nil || first.HTTP.Identity == nil {
		t.Fatal("missing server dependencies")
	}
	ctx := services.WithPublicationActor(t.Context(), "alice")
	allowed, err := first.HTTP.Tenants.UserHasTenant(ctx, "alice", "acme")
	if err != nil || !allowed {
		t.Fatalf("configured membership: %v, %v", allowed, err)
	}
	const path = "/tenants/acme/docs/report"
	m, err := first.HTTP.Uploads.UploadStream(ctx, path, strings.NewReader("payload"), "key")
	if err != nil || m.OperationID == "" || m.Replayed || m.CleanupPending {
		t.Fatalf("first publication: %+v, %v", m, err)
	}
	second := container.Servers()
	replay, err := second.HTTP.Uploads.UploadStream(ctx, path, strings.NewReader("payload"), "key")
	if err != nil || !replay.Replayed || replay.OperationID != m.OperationID {
		t.Fatalf("expected durable replay of %s, got %+v, %v", m.OperationID, replay, err)
	}
	if _, err := second.HTTP.Uploads.Upload(ctx, path, []byte("too long")); err == nil {
		t.Fatal("configured upload size limit was ignored")
	}
}

func TestStageLimits(t *testing.T) {
	for _, invalid := range []string{"", "0", "-1", "bad", "9223372036854775808"} {
		t.Setenv("UPLOAD_STAGE_TENANT_BYTES", invalid)
		if _, err := stageLimits(); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	t.Setenv("UPLOAD_STAGE_TENANT_BYTES", "42")
	if got, err := stageLimits(); err != nil || got.TenantBytes != 42 {
		t.Fatal(got, err)
	}
}
