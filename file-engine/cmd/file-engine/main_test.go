package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestAPIProcess(_ *testing.T) {
	if os.Getenv("FSM_API_STARTUP_TEST") != "1" {
		return
	}
	// Guard against a signal arriving between a server startup log and main's
	// signal.Notify call. The parent repeats the signal until main observes it.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(guard)
	main()
}

func apiCommand(t *testing.T, ctx context.Context, overrides ...string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestAPIProcess$"}
	if coverageDir := flag.Lookup("test.gocoverdir"); coverageDir != nil && coverageDir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+coverageDir.Value.String())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(),
		"FSM_API_STARTUP_TEST=1",
		"ENV_PROFILE=test",
		"MALWARE_SCANNER_TYPE=stub",
		"UPLOAD_REQUIRE_CLEAN_SCAN=true",
		"UPLOAD_STAGE_TENANT_BYTES=1048576",
		"UPLOAD_STAGE_VOLUME_BYTES=10485760",
		"UPLOAD_STAGE_TENANT_COUNT=10",
		"UPLOAD_STAGE_VOLUME_COUNT=100",
		"STORAGE_BACKEND=local",
		"FILE_BASE_ROOT="+t.TempDir(),
		"REDIS_ADDR=127.0.0.1:1",
		"POSTGRES_DSN=postgres://fixture@127.0.0.1:1/fixture?sslmode=disable",
		"PGSERVICE=",
		"PGSERVICEFILE=",
		"JWT_SECRET=synthetic-api-startup-secret",
		"JWT_PUBLIC_KEY_PEM=",
		"JWT_JWKS_URL=",
		"JWT_ISSUER=",
		"JWT_AUDIENCE=",
		"JWT_ACTOR_ID_CLAIM=sub",
		"GOVERNANCE_POLICY_FILE=",
		"GOVERNANCE_POLICY_SOURCE=",
		"AUDIT_IMMUTABLE_SINK_TYPE=",
		"AUDIT_IMMUTABLE_SINK_PATH=",
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		"GRPC_ADDR=127.0.0.1:0",
		"HTTP_ADDR=127.0.0.1:0",
	)
	cmd.Env = append(cmd.Env, overrides...)
	return cmd
}

func TestAPIStartupFailures(t *testing.T) {
	for _, tc := range []struct {
		name, setting, message string
	}{
		{name: "tracing", setting: "OTEL_EXPORTER_OTLP_ENDPOINT=ftp://invalid", message: "tracing init:"},
		{name: "HTTP port occupied", setting: "HTTP_ADDR", message: "http server:"},
		{name: "gRPC port occupied", setting: "GRPC_ADDR", message: "grpc server:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setting := tc.setting
			if setting == "HTTP_ADDR" || setting == "GRPC_ADDR" {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				setting += "=" + listener.Addr().String()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			output, err := apiCommand(t, ctx, setting).CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("startup exit=%v, output=%s", err, output)
			}
			for line := range bytes.SplitSeq(output, []byte("\n")) {
				start := bytes.IndexByte(line, '{')
				if start < 0 {
					continue
				}
				var entry struct{ Level, Message string }
				if err := json.Unmarshal(line[start:], &entry); err != nil {
					t.Fatalf("invalid JSON startup log: %s: %v", line, err)
				}
				if entry.Level == "fatal" && strings.HasPrefix(entry.Message, tc.message) {
					return
				}
			}
			t.Fatalf("missing fatal %q diagnostic: %s", tc.message, output)
		})
	}
}

type apiOutput struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	started chan struct{}
	noticed bool
}

func (w *apiOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buffer.Write(p)
	text := w.buffer.String()
	if !w.noticed && strings.Contains(text, "HTTP listening on") && strings.Contains(text, "gRPC listening on") {
		w.noticed = true
		close(w.started)
	}
	return n, err
}

func (w *apiOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buffer.String()
}

func TestAPIExitsOnSignals(t *testing.T) {
	for _, stop := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(stop.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			output := &apiOutput{started: make(chan struct{})}
			cmd := apiCommand(t, ctx)
			cmd.Stdout, cmd.Stderr = output, output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-output.started:
			case err := <-done:
				t.Fatalf("API exited before starting both servers: %v: %s", err, output.String())
			case <-ctx.Done():
				err := <-done
				t.Fatalf("API startup timed out: %v: %s", err, output.String())
			}
			ticker := time.NewTicker(25 * time.Millisecond)
			defer ticker.Stop()
			for {
				if err := cmd.Process.Signal(stop); err != nil && !errors.Is(err, os.ErrProcessDone) {
					cancel()
					waitErr := <-done
					t.Fatalf("sending %s: %v; API exit: %v", stop, err, waitErr)
				}
				select {
				case err := <-done:
					text := output.String()
					if err != nil || !strings.Contains(text, `"message":"shutdown signal received"`) || !strings.Contains(text, `"message":"exiting"`) || strings.Contains(text, `"level":"fatal"`) {
						t.Fatalf("API signal exit=%v, output=%s", err, text)
					}
					return
				case <-ctx.Done():
					err := <-done
					t.Fatalf("API did not exit after %s: %v: %s", stop, err, output.String())
				case <-ticker.C:
				}
			}
		})
	}
}
