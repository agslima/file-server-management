package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type authTestStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authTestStream) Context() context.Context { return s.ctx }

type grpcAuthCase struct {
	name       string
	md         metadata.MD
	reject     bool
	handlerErr error
}

func (tc grpcAuthCase) handle(t *testing.T, ctx context.Context) error {
	t.Helper()
	if tc.reject {
		t.Fatal("rejected credentials reached the handler")
	}
	a, ok := FromContext(ctx)
	if !ok || a.UserID != "user-42" || !slices.Equal(a.Roles, []string{"viewer"}) {
		t.Fatal("handler did not receive the authenticated subject and roles")
	}
	return tc.handlerErr
}

func (tc grpcAuthCase) checkResult(t *testing.T, calls int, err error) {
	t.Helper()
	if tc.reject {
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("got %v, want Unauthenticated", err)
		}
		return
	}
	if calls != 1 || !errors.Is(err, tc.handlerErr) {
		t.Fatalf("got %d handler calls and error %v, want one call and %v", calls, err, tc.handlerErr)
	}
}

func TestGRPCAuthInterceptors(t *testing.T) {
	const secret = "test-secret"
	verifier, err := NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	authorization := func(key string, expiry time.Time) string {
		t.Helper()
		token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
			"sub": "user-42", "roles": []string{"viewer"}, "exp": expiry.Unix(),
		})
		signed, err := token.SignedString([]byte(key))
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + signed
	}
	now := time.Now()
	valid := authorization(secret, now.Add(time.Hour))
	expired := authorization(secret, now.Add(-time.Hour))
	wrongKey := authorization("other-secret", now.Add(time.Hour))
	handlerErr := status.Error(codes.PermissionDenied, "handler denied access")

	for _, tc := range []grpcAuthCase{
		{"missing metadata", nil, true, nil},
		{"missing authorization", metadata.Pairs("x-request-id", "test"), true, nil},
		{"empty authorization", metadata.Pairs("authorization", ""), true, nil},
		{"malformed token", metadata.Pairs("authorization", "Bearer malformed"), true, nil},
		{"wrong signature", metadata.Pairs("authorization", wrongKey), true, nil},
		{"expired token", metadata.Pairs("authorization", expired), true, nil},
		{"valid token", metadata.Pairs("authorization", valid), false, nil},
		{"mixed case header", metadata.MD{"Authorization": {valid}}, false, nil},
		{"uppercase header", metadata.MD{"AUTHORIZATION": {valid}}, false, nil},
		{"handler error", metadata.Pairs("authorization", valid), false, handlerErr},
	} {
		ctx := t.Context()
		if tc.md != nil {
			ctx = metadata.NewIncomingContext(ctx, tc.md)
		}

		t.Run("unary/"+tc.name, func(t *testing.T) {
			calls := 0
			response, err := GRPCAuthInterceptor(verifier)(ctx, "request", &grpc.UnaryServerInfo{},
				func(ctx context.Context, req any) (any, error) {
					calls++
					return req, tc.handle(t, ctx)
				})
			tc.checkResult(t, calls, err)
			if tc.reject && response != nil {
				t.Fatal("rejected call returned a response")
			}
			if !tc.reject && response != "request" {
				t.Fatal("unary request or response was lost")
			}
		})

		t.Run("stream/"+tc.name, func(t *testing.T) {
			calls := 0
			stream := &authTestStream{ctx: ctx}
			err := GRPCStreamAuthInterceptor(verifier)(nil, stream, &grpc.StreamServerInfo{},
				func(_ any, stream grpc.ServerStream) error {
					calls++
					return tc.handle(t, stream.Context())
				})
			tc.checkResult(t, calls, err)
		})
	}
}
