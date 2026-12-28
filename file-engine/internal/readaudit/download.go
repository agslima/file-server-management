// Package readaudit defines the download event contract shared by HTTP and gRPC.
package readaudit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

type Emitter interface {
	EmitTaskEvent(context.Context, string, string, string, string, ...map[string]string)
}

// Download is scoped to one request. Tenant is set only after authorization.
type Download struct {
	Sink      Emitter
	Transport string
	ID        string
	Actor     auth.AuthContext
	Path      string
	Tenant    string
}

func (d Download) Deny(ctx context.Context, reason string) {
	d.emit(ctx, "object.download.denied", "denied", reason)
}

func (d Download) Fail(ctx context.Context, reason string) {
	d.emit(ctx, "object.download.failed", "failed", reason)
}

func (d Download) Attempt(ctx context.Context) {
	d.emit(ctx, "object.read", "attempt", "authorized")
}

func (d Download) Complete(ctx context.Context) {
	d.emit(ctx, "object.download", "success", "stream_complete")
}

func (d Download) emit(ctx context.Context, event, result, reason string) {
	if d.Sink == nil {
		return
	}
	fields := map[string]string{
		"source":    "file-engine-api",
		"transport": d.Transport,
		"action":    "object.download",
		"result":    result,
		"reason":    reason,
	}
	if event == "object.read" {
		fields["action"] = event
	}
	if d.Actor.UserID != "" {
		fields["actor_id"] = d.Actor.EffectiveActorID()
		fields["actor_subject"] = d.Actor.UserID
		fields["actor_email"] = d.Actor.Email
		fields["actor_groups"] = strings.Join(d.Actor.Groups, ",")
		fields["actor_roles"] = strings.Join(d.Actor.Roles, ",")
		fields["identity_source"] = "jwt"
	}
	if d.Tenant != "" {
		fields["tenant_id"] = d.Tenant
	}
	if d.Path != "" {
		sum := sha256.Sum256([]byte(d.Path))
		fields["resource_sha256"] = hex.EncodeToString(sum[:])
	}
	// A disconnected client must not cancel its own failure record.
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	d.Sink.EmitTaskEvent(auditCtx, event, "", d.ID, reason, fields)
}
