package readaudit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

type downloadRecorder struct {
	calls                      int
	event, taskID, id, message string
	fields                     map[string]string
	bounded                    bool
}

func (r *downloadRecorder) EmitTaskEvent(ctx context.Context, event, taskID, id, message string, fields ...map[string]string) {
	r.calls++
	r.event, r.taskID, r.id, r.message = event, taskID, id, message
	deadline, ok := ctx.Deadline()
	r.bounded = ok && ctx.Err() == nil && time.Until(deadline) <= 2*time.Second
	if len(fields) == 1 {
		r.fields = fields[0]
	}
}

func TestDownloadAuditLifecycle(t *testing.T) {
	const path = "/tenants/acme/report"
	sink := &downloadRecorder{}
	d := Download{
		Sink: sink, ID: "req-1", Transport: "grpc", Path: path, Tenant: "acme",
		Actor: auth.AuthContext{UserID: "alice", ActorID: "actor-1", Email: "alice@example.invalid", Groups: []string{"a", "b"}, Roles: []string{"reader", "viewer"}},
	}
	d.Attempt(t.Context())
	want := map[string]string{
		"source": "file-engine-api", "transport": "grpc", "action": "object.read", "result": "attempt", "reason": "authorized",
		"actor_id": "actor-1", "actor_subject": "alice", "actor_email": "alice@example.invalid", "actor_groups": "a,b", "actor_roles": "reader,viewer", "identity_source": "jwt",
		"tenant_id": "acme", "resource_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(path))),
	}
	sink.check(t, 1, "object.read", want)
	d.Complete(t.Context())
	want["action"], want["result"], want["reason"] = "object.download", "success", "stream_complete"
	sink.check(t, 2, "object.download", want)
}

func TestDownloadAuditAnonymousDenial(t *testing.T) {
	sink := &downloadRecorder{}
	d := Download{Sink: sink, ID: "req-1", Transport: "http"}
	d.Deny(t.Context(), "authentication")
	sink.check(t, 1, "object.download.denied", map[string]string{
		"source": "file-engine-api", "transport": "http", "action": "object.download", "result": "denied", "reason": "authentication",
	})
}

func TestDownloadAuditSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sink := &downloadRecorder{}
	d := Download{Sink: sink, ID: "req-1", Transport: "grpc", Actor: auth.AuthContext{UserID: "alice"}}
	d.Fail(ctx, "canceled")
	sink.check(t, 1, "object.download.failed", map[string]string{
		"source": "file-engine-api", "transport": "grpc", "action": "object.download", "result": "failed", "reason": "canceled",
		"actor_id": "alice", "actor_subject": "alice", "actor_email": "", "actor_groups": "", "actor_roles": "", "identity_source": "jwt",
	})
}

func TestDownloadWithoutSink(t *testing.T) {
	Download{}.Complete(t.Context())
}

func (r *downloadRecorder) check(t *testing.T, calls int, event string, fields map[string]string) {
	t.Helper()
	if r.calls != calls || r.event != event || r.taskID != "" || r.id != "req-1" || r.message != fields["reason"] || !r.bounded || !maps.Equal(r.fields, fields) {
		t.Fatalf("unexpected audit record for %s: %+v", event, r)
	}
}
