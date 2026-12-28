package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func TestDownloadAuditRejections(t *testing.T) {
	const target = "/tenants/acme/report"
	member := tenantResolverForTests()
	alice := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	for _, tc := range []struct {
		name, path    string
		ctx           context.Context
		tenants       auth.TenantResolver
		code          codes.Code
		event, reason string
	}{
		{"anonymous", target, t.Context(), member, codes.Unauthenticated, "object.download.denied", "authentication"},
		{"traversal", "/tenants/acme/../report", alice, member, codes.InvalidArgument, "object.download.denied", "invalid_path"},
		{"unscoped", "/docs/report", alice, member, codes.InvalidArgument, "object.download.denied", "invalid_path"},
		{"non-member", "/tenants/beta/report", alice, member, codes.PermissionDenied, "object.download.denied", "access"},
		{"resolver unavailable", target, alice, auth.NewPostgresTenantResolver(nil), codes.Internal, "object.download.failed", "tenant_resolution"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auditor := &auditSpy{}
			h := NewGRPCHandler(nil, nil, nil, auth.NewInMemoryACLStore(), tc.tenants, nil, auditor)
			ctx := metadata.NewIncomingContext(tc.ctx, metadata.Pairs("x-request-id", "read-rejected"))
			err := h.DownloadObject(&pb.DownloadObjectRequest{Path: tc.path}, &fakeDownloadStream{ctx: ctx})
			if status.Code(err) != tc.code {
				t.Fatalf("expected %v, got %v", tc.code, err)
			}
			var downloads []auditSpyEvent
			for _, e := range auditor.events {
				if e.event == "object.read" || e.event == "object.download" || e.event == "object.download.failed" || e.event == "object.download.denied" {
					downloads = append(downloads, e)
				}
			}
			want := auditSpyEvent{event: tc.event, message: tc.reason, correlationID: "read-rejected"}
			if len(downloads) != 1 || downloads[0] != want {
				t.Fatalf("expected only %+v, got %+v", want, downloads)
			}
		})
	}
}

func TestAuditStreamRejectionOnlyForDownloads(t *testing.T) {
	auditor := &auditSpy{}
	h := NewGRPCHandler(nil, nil, nil, nil, nil, nil, auditor)
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-request-id", "  "))
	h.AuditStreamRejection(ctx, pb.FileEngine_ListObjects_FullMethodName, "", "authentication")
	if len(auditor.events) != 0 {
		t.Fatal("unexpected download event for list")
	}
	h.AuditStreamRejection(ctx, pb.FileEngine_DownloadObject_FullMethodName, "", "authentication")
	if len(auditor.events) != 1 {
		t.Fatalf("expected one denial: %+v", auditor.events)
	}
	e := auditor.events[0]
	if e.event != "object.download.denied" || e.message != "authentication" || e.correlationID == "" || e.correlationID == "  " {
		t.Fatalf("unexpected denial: %+v", e)
	}
}

type brokenDownloadStream struct{ *fakeDownloadStream }

func (s brokenDownloadStream) Send(*pb.DownloadChunk) error { return io.ErrClosedPipe }

func TestDownloadAuditStorageAndSendFailure(t *testing.T) {
	const target = "/tenants/acme/report"
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("other", "value"))
	for _, tc := range []struct {
		reason string
		cause  error
	}{
		{"open", os.ErrNotExist},
		{"transfer", io.ErrClosedPipe},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			st := localstorage.New(t.TempDir())
			if tc.reason == "transfer" {
				if err := st.AtomicWrite(ctx, target, bytes.NewBufferString("report")); err != nil {
					t.Fatal(err)
				}
			}
			auditor := &auditSpy{}
			h := NewGRPCHandler(nil, services.NewObjectService(st), nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, auditor)
			err := h.DownloadObject(&pb.DownloadObjectRequest{Path: target}, brokenDownloadStream{&fakeDownloadStream{ctx: ctx}})
			if !errors.Is(err, tc.cause) {
				t.Fatalf("expected %v, got %v", tc.cause, err)
			}
			checkFailedDownloadEvents(t, auditor.events, tc.reason)
		})
	}
}

func checkFailedDownloadEvents(t *testing.T, events []auditSpyEvent, reason string) {
	t.Helper()
	if len(events) != 3 || events[0].event != "auth.decision.allowed" || events[1].event != "object.read" ||
		events[2].event != "object.download.failed" || events[2].message != reason {
		t.Fatalf("unexpected audit sequence: %+v", events)
	}
	if events[0].correlationID == "" || events[0].correlationID != events[1].correlationID || events[1].correlationID != events[2].correlationID {
		t.Fatalf("uncorrelated audit sequence: %+v", events)
	}
}

func TestSendDownloadChunksReadFailure(t *testing.T) {
	src := io.MultiReader(bytes.NewBufferString("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	digest, err := sendDownloadChunks(src, &fakeDownloadStream{ctx: t.Context()})
	if !errors.Is(err, io.ErrUnexpectedEOF) || digest != "" {
		t.Fatalf("unexpected digest %q or error %v", digest, err)
	}
}

func TestListObjectsRejectsInvalidReadTargets(t *testing.T) {
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	h := NewGRPCHandler(nil, services.NewObjectService(localstorage.New(t.TempDir())), nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)
	for _, prefix := range []string{"/tenants/acme/../other", "/outside"} {
		if _, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: prefix}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%q: expected invalid argument, got %v", prefix, err)
		}
	}
	if _, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme/missing"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing prefix: %v", err)
	}
}
