package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	previous, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	var output bytes.Buffer
	log.SetOutput(&output)
	log.SetFlags(0)
	log.SetPrefix("")
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(flags)
		log.SetPrefix(prefix)
	})
	return &output
}

func decodeEntry(t *testing.T, output string) map[string]any {
	t.Helper()
	var entry map[string]any
	if err := json.Unmarshal([]byte(output), &entry); err != nil {
		t.Fatalf("invalid JSON log %q: %v", output, err)
	}
	return entry
}

func TestEventIncludesFieldsAndDoesNotMutateInputs(t *testing.T) {
	output := captureLogs(t)
	l := New("INFO")
	fields := map[string]any{"tenant_id": "acme", "actor_id": "alice", "task_id": "task-1", "correlation_id": "request-1", "trace_id": "trace-1", "attempt": 2}
	wantFields := map[string]any{"tenant_id": "acme", "actor_id": "alice", "task_id": "task-1", "correlation_id": "request-1", "trace_id": "trace-1", "attempt": 2}
	start := time.Now().UTC()
	l.Event("info", "task queued", fields)
	entry := decodeEntry(t, output.String())
	if entry["level"] != "info" || entry["message"] != "task queued" || entry["service"] != "file-engine" || entry["attempt"] != float64(2) {
		t.Fatalf("unexpected log entry: %+v", entry)
	}
	for _, key := range []string{"tenant_id", "actor_id", "task_id", "correlation_id", "trace_id"} {
		if entry[key] != fields[key] {
			t.Errorf("field %s=%v, want %v", key, entry[key], fields[key])
		}
	}
	ts, ok := entry["ts"].(string)
	if !ok {
		t.Fatal("timestamp is missing or not a string")
	}
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || !strings.HasSuffix(ts, "Z") || parsed.Before(start) || parsed.After(time.Now().UTC()) {
		t.Fatalf("invalid UTC timestamp %q: %v", ts, err)
	}
	if !reflect.DeepEqual(fields, wantFields) {
		t.Fatalf("caller fields mutated: %+v", fields)
	}
	base := l.cloneBase()
	base["service"] = "changed"
	if l.cloneBase()["service"] != "file-engine" {
		t.Fatal("log entries share mutable base fields")
	}
}

func TestDebugFilteringAndOtherLevels(t *testing.T) {
	for _, tc := range []struct {
		configured, event string
		want              bool
	}{
		{configured: "debug", event: "debug", want: true},
		{configured: "DeBuG", event: "debug", want: true},
		{configured: "info", event: "debug"},
		{configured: "", event: "debug"},
		{configured: "error", event: "info", want: true},
		{configured: "info", event: "custom", want: true},
	} {
		t.Run(tc.configured+"/"+tc.event, func(t *testing.T) {
			output := captureLogs(t)
			New(tc.configured).Event(tc.event, "message", nil)
			if !tc.want {
				if output.Len() != 0 {
					t.Fatalf("suppressed event was logged: %s", output)
				}
				return
			}
			entry := decodeEntry(t, output.String())
			if entry["level"] != tc.event || entry["message"] != "message" {
				t.Fatalf("unexpected entry: %+v", entry)
			}
		})
	}
}

func TestConvenienceMethods(t *testing.T) {
	for _, tc := range []struct {
		name, level, message string
		emit                 func(*Logger)
	}{
		{name: "Info", level: "info", message: "item 7", emit: func(l *Logger) { l.Info("item ", 7) }},
		{name: "Infof", level: "info", message: "item=7", emit: func(l *Logger) { l.Infof("item=%d", 7) }},
		{name: "Warnf", level: "warn", message: "item=7", emit: func(l *Logger) { l.Warnf("item=%d", 7) }},
		{name: "Debug", level: "debug", message: "item 7", emit: func(l *Logger) { l.Debug("item ", 7) }},
		{name: "Debugf", level: "debug", message: "item=7", emit: func(l *Logger) { l.Debugf("item=%d", 7) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := captureLogs(t)
			tc.emit(New("debug"))
			entry := decodeEntry(t, output.String())
			if entry["level"] != tc.level || entry["message"] != tc.message {
				t.Fatalf("entry=%+v, want %s: %s", entry, tc.level, tc.message)
			}
		})
	}
}

func TestMarshalFailureProducesErrorEntry(t *testing.T) {
	output := captureLogs(t)
	New("info").Event("info", "cannot encode", map[string]any{"unsupported": make(chan int)})
	entry := decodeEntry(t, output.String())
	message, ok := entry["error"].(string)
	if entry["level"] != "error" || entry["message"] != "log marshal failed" || !ok || !strings.Contains(message, "unsupported type") {
		t.Fatalf("unexpected marshal failure entry: %+v", entry)
	}
}

func TestFatalExitsAfterLogging(t *testing.T) {
	if mode := os.Getenv("FILE_ENGINE_TEST_FATAL_LOG"); mode != "" {
		log.SetFlags(0)
		log.SetPrefix("")
		if mode == "Fatal" {
			New("info").Fatal("fatal ", 7)
		} else {
			New("info").Fatalf("fatal=%d", 7)
		}
		t.Fatal("fatal logger returned without exiting")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, message string }{{"Fatal", "fatal 7"}, {"Fatalf", "fatal=7"}} {
		t.Run(tc.method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestFatalExitsAfterLogging$")
			cmd.Env = append(os.Environ(), "FILE_ENGINE_TEST_FATAL_LOG="+tc.method)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("exit error=%v, output=%s", err, output)
			}
			entry := decodeEntry(t, string(output))
			if entry["level"] != "fatal" || entry["message"] != tc.message || entry["service"] != "file-engine" {
				t.Fatalf("unexpected fatal entry: %+v", entry)
			}
		})
	}
}
