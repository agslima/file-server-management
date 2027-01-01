package di

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/config"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
)

func containerTestEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GOVERNANCE_POLICY_FILE", "GOVERNANCE_POLICY_SOURCE", "GOVERNANCE_POLICY_SOURCE_HMAC_KEY",
		"AUDIT_IMMUTABLE_SINK_PATH", "JWT_PUBLIC_KEY_PEM", "JWT_JWKS_URL", "POSTGRES_DSN",
		"MALWARE_SCANNER_TLS_CA_FILE", "MALWARE_SCANNER_TLS_CERT_FILE", "MALWARE_SCANNER_TLS_KEY_FILE",
	} {
		t.Setenv(key, "")
	}
	for key, value := range map[string]string{
		"ENV_PROFILE": "test", "MALWARE_SCANNER_TYPE": "stub", "UPLOAD_REQUIRE_CLEAN_SCAN": "true",
		"STORAGE_BACKEND": "local", "FILE_BASE_ROOT": t.TempDir(), "JWT_SECRET": "container-fixture-secret",
		"REDIS_ADDR": "127.0.0.1:1", "UPLOAD_STAGE_TENANT_BYTES": "1048576", "UPLOAD_STAGE_VOLUME_BYTES": "10485760",
		"UPLOAD_STAGE_TENANT_COUNT": "10", "UPLOAD_STAGE_VOLUME_COUNT": "100",
	} {
		t.Setenv(key, value)
	}
}

func containerTestConfig() *config.Config {
	cfg := config.LoadFromEnv()
	// LoadFromEnv defaults an empty DSN to the dev database; these fixtures
	// deliberately exercise both the unavailable and configured cases.
	cfg.PostgresDSN = os.Getenv("POSTGRES_DSN")
	return cfg
}

type driftLog struct{ seen chan struct{} }

func (w driftLog) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "governance drift detected against source version=fixture-v1") {
		select {
		case w.seen <- struct{}{}:
		default:
		}
	}
	return os.Stderr.Write(p)
}

func TestContainerStartupProcess(t *testing.T) {
	mode := os.Getenv("FSM_CONTAINER_STARTUP_TEST")
	if mode == "" {
		return
	}
	drift := driftLog{seen: make(chan struct{}, 1)}
	log.SetOutput(drift)
	servers := BuildContainer(containerTestConfig(), logger.New("error")).Servers()
	if mode != "governance" {
		t.Fatal("startup unexpectedly succeeded")
	}
	effective := servers.HTTP.Uploads.EffectivePolicy("acme")
	if effective.TenantPolicy.QuotaBytes != 7 || effective.SourceVersion != "fixture-v1" {
		t.Fatalf("governance configuration not applied: %+v", effective)
	}
	select {
	case <-drift.seen:
		if !servers.HTTP.Uploads.EffectivePolicy("acme").DriftDetected {
			t.Fatal("monitor logged drift without updating policy state")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("governance drift monitor made no progress")
	}
}

func containerProcess(t *testing.T, mode string) ([]byte, error) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	args := []string{"-test.run=^TestContainerStartupProcess$"}
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+dir.Value.String())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(), "FSM_CONTAINER_STARTUP_TEST="+mode)
	return cmd.CombinedOutput()
}

func TestContainerStartupRejectsInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct{ name, key, value, diagnostic string }{
		{"scan enforcement", "UPLOAD_REQUIRE_CLEAN_SCAN", "false", "upload scanner configuration:"},
		{"storage", "STORAGE_BACKEND", "unsupported", "storage init:"},
		{"postgres", "POSTGRES_DSN", "postgres://%invalid", "pg pool:"},
		{"JWT key", "JWT_PUBLIC_KEY_PEM", "not a PEM key", "jwt verifier:"},
		{"staging limits", "UPLOAD_STAGE_VOLUME_COUNT", "0", "upload staging:"},
		{"governance file", "GOVERNANCE_POLICY_FILE", "missing-policy.json", "governance policy:"},
		{"governance source", "GOVERNANCE_POLICY_SOURCE", "missing-source.json", "governance policy source:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			containerTestEnv(t)
			t.Setenv(tc.key, tc.value)
			output, err := containerProcess(t, "fatal")
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(string(output), tc.diagnostic) || !strings.Contains(string(output), `"level":"fatal"`) {
				t.Fatalf("startup exit=%v, want fatal %q; output=%s", err, tc.diagnostic, output)
			}
		})
	}
}

func TestContainerLoadsPolicyAndMonitorsSourceDrift(t *testing.T) {
	containerTestEnv(t)
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.json")
	source := filepath.Join(dir, "source.json")
	for path, body := range map[string]string{
		policy: `{"default":{"quota_bytes":7}}`,
		source: `{"version":"fixture-v1","policy":{"default":{"quota_bytes":11}}}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GOVERNANCE_POLICY_FILE", policy)
	t.Setenv("GOVERNANCE_POLICY_SOURCE", source)
	t.Setenv("GOVERNANCE_DRIFT_CHECK_INTERVAL_SECONDS", "1")
	if output, err := containerProcess(t, "governance"); err != nil {
		t.Fatalf("governance startup failed: %v; output=%s", err, output)
	}
}

func TestContainerReadinessWiresConfiguredDependencies(t *testing.T) {
	for _, postgres := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[postgres], func(t *testing.T) {
			containerTestEnv(t)
			if postgres {
				t.Setenv("POSTGRES_DSN", "postgres://fixture@127.0.0.1:1/fixture?sslmode=disable")
			}
			servers := BuildContainer(containerTestConfig(), logger.New("error")).Servers()
			if postgres {
				if _, ok := servers.HTTP.ACLStore.(*auth.PostgresACLStore); !ok {
					t.Fatalf("ACL store=%T, want PostgreSQL", servers.HTTP.ACLStore)
				}
				if _, ok := servers.HTTP.Tenants.(*auth.PostgresTenantResolver); !ok {
					t.Fatalf("tenant resolver=%T, want PostgreSQL", servers.HTTP.Tenants)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			req := httptest.NewRequest(http.MethodGet, "/readyz", http.NoBody).WithContext(ctx)
			response := httptest.NewRecorder()
			servers.HTTP.Routes(runtime.NewServeMux()).ServeHTTP(response, req)
			var body struct {
				Ready  bool
				Checks []struct {
					Name   string
					Ready  bool
					Reason string
				}
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{"storage": true, "queue": false}
			if postgres {
				want["postgres"], want["tenant-membership-schema"] = false, false
			}
			if response.Code != http.StatusServiceUnavailable || body.Ready || len(body.Checks) != len(want) {
				t.Fatalf("readiness status=%d body=%s", response.Code, response.Body.String())
			}
			for _, check := range body.Checks {
				ready, ok := want[check.Name]
				if !ok || check.Ready != ready || (!ready && check.Reason == "") {
					t.Errorf("unexpected readiness check: %+v", check)
				}
				delete(want, check.Name)
			}
			if len(want) != 0 {
				t.Fatalf("missing readiness checks: %v", want)
			}
		})
	}
}
