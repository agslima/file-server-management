package tasks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/readaudit"
)

func TestLogAuditEmitterPreservesDownloadMetadata(t *testing.T) {
	var output bytes.Buffer
	defer log.SetOutput(log.Writer())
	defer log.SetFlags(log.Flags())
	log.SetOutput(&output)
	log.SetFlags(0)

	const path = "/tenants/acme/private/report"
	download := readaudit.Download{
		Sink: NewDualLayerAuditEmitter(logger.New("info"), nil, ""),
		ID:   "read-test", Transport: "http", Tenant: "acme", Path: path,
	}
	download.Complete(t.Context())

	if bytes.Contains(output.Bytes(), []byte(path)) {
		t.Fatal("raw download path leaked into audit log")
	}
	var record struct {
		Message  string            `json:"audit_message"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Message != "stream_complete" || record.Metadata["resource_sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(path))) ||
		record.Metadata["tenant_id"] != "acme" || record.Metadata["transport"] != "http" || record.Metadata["result"] != "success" {
		t.Fatal("missing download audit reason, resource hash or attribution")
	}

	output.Reset()
	download.Sink.EmitTaskEvent(t.Context(), "object.read", "", download.ID, "authorized", map[string]string{
		"path": path, "actor_email": "private@example.invalid", "actor_id": "alice",
	})
	if bytes.Contains(output.Bytes(), []byte(path)) || bytes.Contains(output.Bytes(), []byte("private@example.invalid")) ||
		!bytes.Contains(output.Bytes(), []byte(`"actor_id":"alice"`)) {
		t.Fatal("unexpected audit metadata disclosure or missing actor ID")
	}
}

func TestNewDualLayerAuditEmitterWithNoOptionalSinksFallsBackToLog(t *testing.T) {
	a := NewDualLayerAuditEmitter(logger.New("debug"), nil, "")
	if _, ok := a.(*logAuditEmitter); !ok {
		t.Fatalf("expected log audit emitter fallback, got %T", a)
	}
}

func TestNewDualLayerAuditEmitterWritesToImmutableSink(t *testing.T) {
	t.Parallel()
	p := t.TempDir() + "/audit.ndjson"

	a := NewDualLayerAuditEmitter(logger.New("debug"), nil, p)
	a.EmitTaskEvent(context.Background(), "task.succeeded", "task-1", "corr-1", "ok")

	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read immutable sink: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, `"event":"task.succeeded"`) {
		t.Fatalf("expected event in sink, got %q", got)
	}
	if !strings.Contains(got, `"task_id":"task-1"`) {
		t.Fatalf("expected task id in sink, got %q", got)
	}
}
