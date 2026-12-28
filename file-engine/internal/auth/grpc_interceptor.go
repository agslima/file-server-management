package auth

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// GRPCAuthInterceptor extracts `authorization` metadata and stores AuthContext in context.
func GRPCAuthInterceptor(verifier *JWTVerifier) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "missing metadata")
		}
		vals := md.Get("authorization")
		if len(vals) == 0 {
			return nil, status.Error(codes.Unauthenticated, "missing authorization")
		}

		a, err := verifier.ParseAuthContext(vals[0])
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "invalid token")
		}

		ctx = WithAuthContext(ctx, a)
		return handler(ctx, req)
	}
}

type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedServerStream) Context() context.Context {
	return w.ctx
}

// StreamRejectionAuditor lets the registered service record pre-dispatch denials.
// Only normalized targets and fixed reason codes are passed to this hook.
type StreamRejectionAuditor interface {
	AuditStreamRejection(ctx context.Context, method, target, reason string)
}

// GRPCStreamAuthInterceptor extracts `authorization` metadata and stores AuthContext in stream context.
func GRPCStreamAuthInterceptor(verifier *JWTVerifier) grpc.StreamServerInterceptor {
	return func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		reject := func(message string) error {
			if auditor, ok := srv.(StreamRejectionAuditor); ok {
				auditor.AuditStreamRejection(stream.Context(), info.FullMethod, "", "authentication")
			}
			return status.Error(codes.Unauthenticated, message)
		}
		md, ok := metadata.FromIncomingContext(stream.Context())
		if !ok {
			return reject("missing metadata")
		}
		vals := md.Get("authorization")
		if len(vals) == 0 {
			return reject("missing authorization")
		}

		a, err := verifier.ParseAuthContext(vals[0])
		if err != nil {
			return reject("invalid token")
		}

		ctx := WithAuthContext(stream.Context(), a)
		return handler(srv, &wrappedServerStream{ServerStream: stream, ctx: ctx})
	}
}
