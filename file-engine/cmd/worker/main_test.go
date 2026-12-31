package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"testing"
	"time"
)

func TestWorkerProcess(_ *testing.T) {
	if os.Getenv("FSM_WORKER_STARTUP_TEST") != "1" {
		return
	}
	// Keep an early interrupt from taking the default OS exit path. The parent
	// repeats it until main's own signal handler observes it and exits cleanly.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, os.Interrupt)
	defer signal.Stop(guard)
	main()
}

func workerCommand(t *testing.T, ctx context.Context, overrides ...string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestWorkerProcess$"}
	// Normal test-process exits need the runner's coverage directory explicitly;
	// inherit it so the real startup/shutdown path contributes to the report.
	if coverageDir := flag.Lookup("test.gocoverdir"); coverageDir != nil && coverageDir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+coverageDir.Value.String())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(),
		"FSM_WORKER_STARTUP_TEST=1",
		"STORAGE_BACKEND=local",
		"FILE_BASE_ROOT="+t.TempDir(),
		"REDIS_ADDR=127.0.0.1:1",
		"POSTGRES_DSN=postgres://fixture@127.0.0.1:1/fixture?sslmode=disable",
		"PGSERVICE=",
		"PGSERVICEFILE=",
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		"AUDIT_IMMUTABLE_SINK_TYPE=",
		"AUDIT_IMMUTABLE_SINK_PATH=",
	)
	cmd.Env = append(cmd.Env, overrides...)
	return cmd
}

func TestWorkerStartupFailsExplicitly(t *testing.T) {
	for _, tc := range []struct {
		name, setting, message string
	}{
		{name: "tracing", setting: "OTEL_EXPORTER_OTLP_ENDPOINT=ftp://invalid", message: "tracing init:"},
		{name: "storage", setting: "STORAGE_BACKEND=unsupported", message: "storage init:"},
		{name: "postgres", setting: "POSTGRES_DSN=postgres://localhost:invalid/fixture", message: "pg pool:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			output, err := workerCommand(t, ctx, tc.setting).CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("startup error=%v, output=%s", err, output)
			}
			// Standard log prefixes precede the structured JSON entry.
			start := bytes.IndexByte(output, '{')
			if start < 0 {
				t.Fatalf("startup failure has no structured log: %s", output)
			}
			var entry struct{ Level, Message string }
			if err := json.Unmarshal(bytes.TrimSpace(output[start:]), &entry); err != nil {
				t.Fatalf("startup log is invalid JSON: %s: %v", output, err)
			}
			if entry.Level != "fatal" || !strings.HasPrefix(entry.Message, tc.message) {
				t.Fatalf("unexpected startup failure log: %+v", entry)
			}
		})
	}
}

// Block the client's first queue request instead of depending on a Redis
// installation. Readiness proves worker.Start has begun connecting to the queue.
func queueStartupProbe(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stop()
		var first [1]byte
		if _, err := io.ReadFull(conn, first[:]); err != nil {
			return
		}
		close(ready)
		<-ctx.Done()
	}()
	t.Cleanup(func() {
		cancel()
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("queue probe did not shut down")
		}
	})
	return listener.Addr().String(), ready
}

func TestWorkerStartsAndStopsOnInterrupt(t *testing.T) {
	address, ready := queueStartupProbe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := workerCommand(t, ctx, "REDIS_ADDR="+address)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("worker exited before consuming the queue: %v: %s", err, output.String())
	case <-ctx.Done():
		// Join the child before reading output or finishing the test.
		err := <-done
		t.Fatalf("worker did not begin queue consumption: %v", err)
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
			cancel()
			waitErr := <-done
			t.Fatalf("sending interrupt: %v; worker exit: %v", err, waitErr)
		}
		select {
		case err := <-done:
			if err != nil || !strings.Contains(output.String(), `"message":"worker stopping"`) || strings.Contains(output.String(), `"level":"fatal"`) {
				t.Fatalf("worker shutdown error=%v, output=%s", err, output.String())
			}
			return
		case <-ctx.Done():
			err := <-done
			t.Fatalf("worker did not stop after interrupt: %v", err)
		case <-ticker.C:
		}
	}
}
