package di

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

func TestBuildTenantResolverUsesPostgresWhenPoolConfigured(t *testing.T) {
	resolver := buildTenantResolver(&pgxpool.Pool{})
	if _, ok := resolver.(*auth.PostgresTenantResolver); !ok {
		t.Fatalf("expected postgres tenant resolver, got %T", resolver)
	}
}

func TestBuildTenantResolverFallsBackToDenyAllWithoutConfig(t *testing.T) {
	t.Setenv("TENANT_MEMBERSHIPS", "")

	resolver := buildTenantResolver(nil)
	if _, ok := resolver.(*auth.DenyAllTenantResolver); !ok {
		t.Fatalf("expected deny-all tenant resolver, got %T", resolver)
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
