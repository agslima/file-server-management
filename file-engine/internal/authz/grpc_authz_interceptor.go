package authz

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

// errMissingAuthContext is the error message returned when a request lacks
// an authenticated context. Centralized to avoid duplicating the literal.
const errMissingAuthContext = "missing auth context"

func GRPCAuthZInterceptor(store auth.ACLStore) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		perm, ok := MethodPermission[info.FullMethod]
		if !ok {
			if _, ok := auth.FromContext(ctx); !ok {
				return nil, status.Error(codes.Unauthenticated, errMissingAuthContext)
			}
			// Allow unmapped methods to proceed when auth is present.
			// This avoids breaking existing clients when new RPCs are added.
			return handler(ctx, req)
		}

		a, ok := auth.FromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, errMissingAuthContext)
		}

		path, err := ExtractPath(req)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, "cannot extract path")
		}

		if !auth.CanAccess(ctx, a, path, perm, store) {
			return nil, status.Error(codes.PermissionDenied, "access denied")
		}

		return handler(ctx, req)
	}
}

type authzServerStream struct {
	grpc.ServerStream
	authCtx auth.AuthContext
	perm    auth.Permission
	store   auth.ACLStore
	checked bool
	auditor auth.StreamRejectionAuditor
	method  string
}

// RecvMsg authorizes the first resource-bearing request in a stream. The current
// mapped streaming RPC (DownloadObject) is server-streaming: it receives one
// request and then emits response chunks. If a client-streaming or bidirectional
// RPC is added, authorization must be repeated for each resource-bearing request
// or bound to an immutable resource identity established by the first request.
func (s *authzServerStream) RecvMsg(m any) error {
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return err
	}
	if !s.checked {
		s.checked = true
		path, err := ExtractPath(m)
		if err != nil {
			if s.auditor != nil {
				s.auditor.AuditStreamRejection(s.Context(), s.method, "", "invalid_path")
			}
			return status.Error(codes.InvalidArgument, "cannot extract path")
		}
		if !auth.CanAccess(s.Context(), s.authCtx, path, s.perm, s.store) {
			if s.auditor != nil {
				s.auditor.AuditStreamRejection(s.Context(), s.method, path, "access")
			}
			return status.Error(codes.PermissionDenied, "access denied")
		}
	}
	return nil
}

func GRPCAuthZStreamInterceptor(store auth.ACLStore) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		perm, ok := MethodPermission[info.FullMethod]
		if !ok {
			if _, ok := auth.FromContext(stream.Context()); !ok {
				return status.Error(codes.Unauthenticated, errMissingAuthContext)
			}
			// Allow unmapped methods to proceed when auth is present.
			// This avoids breaking existing clients when new RPCs are added.
			return handler(srv, stream)
		}

		a, ok := auth.FromContext(stream.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, errMissingAuthContext)
		}

		auditor, _ := srv.(auth.StreamRejectionAuditor)
		wrapped := &authzServerStream{
			auditor:      auditor,
			method:       info.FullMethod,
			ServerStream: stream,
			authCtx:      a,
			perm:         perm,
			store:        store,
		}
		return handler(srv, wrapped)
	}
}
