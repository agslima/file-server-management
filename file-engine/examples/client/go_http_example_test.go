package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPExampleProcess(_ *testing.T) {
	if os.Getenv("FSM_HTTP_EXAMPLE_TEST") != "1" {
		return
	}
	main()
}

func exampleCommand(t *testing.T, ctx context.Context, base string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestHTTPExampleProcess$"}
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+dir.Value.String())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(), "FSM_HTTP_EXAMPLE_TEST=1", "FILE_ENGINE_BASE_URL="+base, "FILE_ENGINE_TOKEN=synthetic-example-token")
	return cmd
}

func TestHTTPExampleSuccessAndFailurePaths(t *testing.T) {
	for _, tc := range []struct {
		name        string
		readyStatus int
		uploadMode  string
		attempts    int32
		wantError   string
	}{
		{name: "success", readyStatus: http.StatusOK, attempts: 1},
		{name: "readiness failure", readyStatus: http.StatusServiceUnavailable, wantError: "http 503"},
		{name: "transient upload retries then succeeds", readyStatus: http.StatusOK, uploadMode: "retry", attempts: 2},
		{name: "permanent typed API error", readyStatus: http.StatusOK, uploadMode: "denied", attempts: 1, wantError: "typed api error"},
		{name: "transient error exhausts retries", readyStatus: http.StatusOK, uploadMode: "unavailable", attempts: 3, wantError: "typed api error"},
		{name: "malformed JSON exhausts retries", readyStatus: http.StatusOK, uploadMode: "malformed", attempts: 3, wantError: "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var readiness, uploads atomic.Int32
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer synthetic-example-token" {
					t.Error("example request lost its configured bearer header")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/readyz":
					readiness.Add(1)
					if r.Method != http.MethodGet {
						t.Errorf("readiness method=%s, want GET", r.Method)
					}
					w.WriteHeader(tc.readyStatus)
					_, _ = io.WriteString(w, `{"ready":true}`)
				case "/v1/uploads:initiate":
					attempt := uploads.Add(1)
					if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
						t.Error("upload initiation must POST JSON")
					}
					var body struct{ Path string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Path != "/tenants/acme/docs/example.txt" {
						t.Errorf("initiation path=%q, decode error=%v", body.Path, err)
					}
					switch tc.uploadMode {
					case "denied":
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, `{"error":{"code":"AUTHZ_DENY","reason":"access_denied","retryable":false}}`)
						return
					case "unavailable":
						w.WriteHeader(http.StatusServiceUnavailable)
						_, _ = io.WriteString(w, `{"error":{"code":"UNAVAILABLE","retryable":true}}`)
						return
					case "retry":
						if attempt == 1 {
							w.WriteHeader(http.StatusServiceUnavailable)
							_, _ = io.WriteString(w, `{"error":{"code":"UNAVAILABLE","retryable":true}}`)
							return
						}
					case "malformed":
						_, _ = io.WriteString(w, `{`)
						return
					}
					_, _ = io.WriteString(w, `{"upload_id":"upl_example","target_path":"/tenants/acme/docs/example.txt"}`)
				default:
					t.Errorf("unexpected example route: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(fixture.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			output, err := exampleCommand(t, ctx, fixture.URL).CombinedOutput()
			text := string(output)
			if tc.wantError == "" {
				if err != nil || !strings.Contains(text, "ready=true\n") || !strings.Contains(text, "upload initiated: id=upl_example path=/tenants/acme/docs/example.txt") {
					t.Fatalf("example exit=%v, output=%s", err, text)
				}
			} else {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(text, tc.wantError) || strings.Contains(text, "upload initiated:") {
					t.Fatalf("example exit=%v, output=%s, want failure containing %q", err, text, tc.wantError)
				}
			}
			if readiness.Load() != 1 || uploads.Load() != tc.attempts {
				t.Fatalf("readiness requests=%d, uploads=%d; want 1 and %d", readiness.Load(), uploads.Load(), tc.attempts)
			}
		})
	}
}
