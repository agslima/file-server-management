package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/readaudit"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/identity"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

const (
	headerContentType = "Content-Type"
	headerRequestID   = "X-Request-Id"
)

type GRPCServer struct {
	Addr string
	Log  *logger.Logger

	Verifier *auth.JWTVerifier
	ACLStore auth.ACLStore

	Handler pb.FileEngineServer
}

type readinessCheck struct {
	name string
	fn   func(context.Context) error
}

type readinessCheckResult struct {
	Name   string `json:"name"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

type HTTPServer struct {
	Addr     string
	GRPCAddr string
	Log      *logger.Logger

	Verifier *auth.JWTVerifier
	Storage  storage.Storage

	ACLStore      auth.ACLStore
	Uploads       *services.UploadService
	Tenants       auth.TenantResolver
	Identity      *identity.Store
	UploadAuditor UploadAuditEmitter

	DownloadAuditor readaudit.Emitter

	ReadyChecks []readinessCheck

	MaxUploadBytes     int64
	UploadTimeout      time.Duration
	sem                chan struct{}
	rateMu             sync.Mutex
	rateByTenant       map[string]int
	rateByActor        map[string]int
	rateReset          time.Time
	concurrentByTenant map[string]int
	concurrentByActor  map[string]int
}

func NewGRPCServer(addr string, logg *logger.Logger, verifier *auth.JWTVerifier, store auth.ACLStore, handler pb.FileEngineServer) *GRPCServer {
	return &GRPCServer{Addr: addr, Log: logg, Verifier: verifier, ACLStore: store, Handler: handler}
}

// HTTPAuthorization groups the authentication and access checks for HTTP routes.
type HTTPAuthorization struct {
	Verifier *auth.JWTVerifier
	ACLStore auth.ACLStore
	// A nil resolver signals unavailable membership checks, distinct from denial.
	Tenants auth.TenantResolver
}

func NewHTTPServer(addr, grpcAddr string, logg *logger.Logger, access HTTPAuthorization, st storage.Storage, uploads *services.UploadService) *HTTPServer {
	return &HTTPServer{
		Addr: addr, GRPCAddr: grpcAddr, Log: logg, Storage: st, Uploads: uploads,
		Verifier: access.Verifier, ACLStore: access.ACLStore, Tenants: access.Tenants,
		MaxUploadBytes: 20 * 1024 * 1024, UploadTimeout: 30 * time.Second,
		sem: make(chan struct{}, 8), rateByTenant: map[string]int{}, rateByActor: map[string]int{}, concurrentByTenant: map[string]int{}, concurrentByActor: map[string]int{}, rateReset: time.Now().Add(time.Minute),
	}
}

func (h *HTTPServer) AddReadyCheck(name string, check func(context.Context) error) {
	if check == nil {
		return
	}
	h.ReadyChecks = append(h.ReadyChecks, readinessCheck{name: name, fn: check})
}

func (g *GRPCServer) Start() error {
	var lc net.ListenConfig
	lis, err := lc.Listen(context.Background(), "tcp", g.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	metricsUnary := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		grpcCode := codes.OK.String()
		if err != nil {
			grpcCode = status.Code(err).String()
		}
		observability.DefaultMetrics.ObserveGRPCRequest(info.FullMethod, grpcCode, time.Since(start).Milliseconds())
		return resp, err
	}
	metricsStream := func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		err := handler(srv, ss)
		grpcCode := codes.OK.String()
		if err != nil {
			grpcCode = status.Code(err).String()
		}
		observability.DefaultMetrics.ObserveGRPCRequest(info.FullMethod, grpcCode, time.Since(start).Milliseconds())
		return err
	}

	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(
			metricsUnary,
			auth.GRPCAuthInterceptor(g.Verifier),
			authz.GRPCAuthZInterceptor(g.ACLStore),
		),
		grpc.ChainStreamInterceptor(
			metricsStream,
			auth.GRPCStreamAuthInterceptor(g.Verifier),
			authz.GRPCAuthZStreamInterceptor(g.ACLStore),
		),
	}
	srv := grpc.NewServer(opts...)
	pb.RegisterFileEngineServer(srv, g.Handler)
	g.Log.Infof("gRPC listening on %s", g.Addr)
	return srv.Serve(lis)
}

func (h *HTTPServer) Start() error {
	ctx := context.Background()
	mux := runtime.NewServeMux(runtime.WithErrorHandler(gatewayErrorHandler))

	conn, err := grpc.NewClient(h.GRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("dial grpc: %w", err)
	}
	if err := pb.RegisterFileEngineHandler(ctx, mux, conn); err != nil {
		return fmt.Errorf("register gateway: %w", err)
	}

	handler := h.Routes(mux)
	srv := &http.Server{
		Addr:              h.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	if len(h.ReadyChecks) == 0 {
		h.Log.Warnf("no readiness checks configured; /readyz will report ready")
	}

	h.Log.Infof("HTTP listening on %s (proxying to %s)", h.Addr, h.GRPCAddr)
	return srv.ListenAndServe()
}

func guardGatewayDispatch(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux also matches HEAD for GET. Do not let the gateway reinterpret
		// the admitted verb or split an escaped slash into extra path segments.
		path := r.URL.EscapedPath()
		if r.Method == http.MethodHead || r.Header.Get("X-HTTP-Method-Override") != "" ||
			strings.Contains(path, "%2F") || strings.Contains(path, "%2f") {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// Routes mounts the File Engine endpoints alongside the supplied gateway.
func (h *HTTPServer) Routes(mux *runtime.ServeMux) http.Handler {
	root := h.directRoutes()
	gateway := auth.HTTPAuthMiddleware(h.Verifier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux also matches HEAD for GET. Do not let the gateway reinterpret
		// the admitted verb or split an escaped slash into extra path segments.
		if r.Method == http.MethodHead || r.Header.Get("X-HTTP-Method-Override") != "" || strings.Contains(r.PathValue("task_id"), "/") {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	for pattern := range gatewayRPC {
		root.mux.Handle(pattern, gateway)
	}
	return h.instrumentHTTP(root.mux)
}

func (h *HTTPServer) directRoutes() *routeMux {
	root := &routeMux{mux: http.NewServeMux(), classes: make(map[string]routeClass)}
	root.HandleFunc("/metrics", publicRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(headerContentType, "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(observability.DefaultMetrics.SnapshotPrometheus()))
	})
	root.HandleFunc("/healthz", publicRoute, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	root.HandleFunc("/readyz", publicRoute, h.handleReadyz)
	root.HandleFunc("/v1/objects:download", tenantRoute, h.handleDownload)
	root.HandleFunc("/v1/objects:upload", tenantRoute, h.handleUpload)
	root.HandleFunc("/v1/uploads:initiate", tenantRoute, h.handleUploadInitiate)
	root.HandleFunc("/v1/uploads/", tenantRoute, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ":chunk") {
			h.handleUploadChunk(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ":complete") {
			h.handleUploadComplete(w, r)
			return
		}
		h.writeUploadError(w, r, http.StatusNotFound, "not_found", "upload endpoint not found", "")
	})
	root.HandleFunc("/v1/uploads/complete", tenantRoute, h.handleUploadComplete)
	root.HandleFunc("/admin/v1/tenants", adminRoute, h.handleAdminTenants)
	root.HandleFunc("/admin/v1/users", adminRoute, h.handleAdminUsers)
	root.HandleFunc("/admin/v1/memberships", adminRoute, h.handleAdminMemberships)
	root.HandleFunc("/admin/v1/roles", adminRoute, h.handleAdminRoles)
	root.HandleFunc("/admin/v1/access-review", adminRoute, h.handleAccessReview)
	root.HandleFunc("/admin/v1/scan-dlq", adminRoute, h.handleScanDLQ)
	root.HandleFunc("/admin/v1/upload-retirements", adminRoute, h.handleUploadRetirements)
	root.HandleFunc("/admin/v1/quarantine:cleanup", adminRoute, h.handleQuarantineCleanup)
	root.HandleFunc("/admin/v1/quarantine:restore", adminRoute, h.handleQuarantineRestore)
	root.HandleFunc("/admin/v1/lifecycle:cleanup", adminRoute, h.handleLifecycleCleanup)
	root.HandleFunc("/admin/v1/governance:delete", adminRoute, h.handleGovernanceDelete)
	root.HandleFunc("/v1/objects:move", adminRoute, h.handleObjectMove)
	root.HandleFunc("/v1/objects:delete", adminRoute, h.handleObjectDelete)
	root.HandleFunc("/admin/v1/governance:effective", adminRoute, h.handleGovernanceEffective)
	root.HandleFunc("/admin/v1/governance:drift-check", adminRoute, h.handleGovernanceDriftCheck)
	root.HandleFunc("/admin/v1/governance:policy", adminRoute, h.handleGovernancePolicyUpdate)
	root.HandleFunc("/admin/tenants/", adminRoute, h.handleTenantEvidence)
	root.HandleFunc("/admin/v1/cost:tenants", adminRoute, h.handleTenantCostReport)
	root.HandleFunc("/admin/v1/integrity:verify", adminRoute, h.handleIntegrityVerify)
	return root
}

func (h *HTTPServer) instrumentHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get(headerRequestID))
		if requestID == "" {
			requestID = fmt.Sprintf("req-%d", time.Now().UTC().UnixNano())
		}
		r.Header.Set(headerRequestID, requestID)
		ww := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		ww.Header().Set(headerRequestID, requestID)
		start := time.Now()
		next.ServeHTTP(ww, r)
		route := r.URL.Path
		if route == "" {
			route = "/"
		}
		observability.DefaultMetrics.ObserveHTTPRequest(r.Method, route, ww.code, time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(statusCode int) {
	w.code = statusCode
	w.ResponseWriter.WriteHeader(statusCode)
}

type oidcAuthzError struct {
	Code          string `json:"code"`
	Reason        string `json:"reason"`
	TenantID      string `json:"tenant_id,omitempty"`
	RequestID     string `json:"request_id"`
	CorrelationID string `json:"correlation_id"`
}

func gatewayErrorHandler(_ context.Context, mux *runtime.ServeMux, marshaler runtime.Marshaler, w http.ResponseWriter, r *http.Request, err error) {
	st := status.Convert(err)
	if st.Code() != codes.PermissionDenied {
		runtime.DefaultHTTPErrorHandler(context.Background(), mux, marshaler, w, r, err)
		return
	}

	reason := "access_denied"
	tenantID := ""
	for _, detail := range st.Details() {
		info, ok := detail.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		if strings.TrimSpace(info.Reason) != "" {
			reason = strings.ToLower(strings.TrimSpace(info.Reason))
		}
		tenantID = strings.TrimSpace(info.Metadata["tenant_id"])
		break
	}

	requestID := strings.TrimSpace(r.Header.Get(headerRequestID))
	if requestID == "" {
		requestID = fmt.Sprintf("req-%d", time.Now().UTC().UnixNano())
	}

	w.Header().Set(headerContentType, marshaler.ContentType(nil))
	w.WriteHeader(http.StatusForbidden)
	_ = marshaler.NewEncoder(w).Encode(map[string]any{
		"error": oidcAuthzError{
			Code:          "AUTHZ_DENY",
			Reason:        reason,
			TenantID:      tenantID,
			RequestID:     requestID,
			CorrelationID: requestID,
		},
	})
}

func (h *HTTPServer) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(headerContentType, "application/json")
	if len(h.ReadyChecks) == 0 {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"ready": true, "checks": []readinessCheckResult{}})
		return
	}
	results := make([]readinessCheckResult, 0, len(h.ReadyChecks))
	allReady := true
	for _, c := range h.ReadyChecks {
		cctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		err := c.fn(cctx)
		cancel()
		if err != nil {
			allReady = false
			results = append(results, readinessCheckResult{Name: c.name, Ready: false, Reason: err.Error()})
			continue
		}
		results = append(results, readinessCheckResult{Name: c.name, Ready: true})
	}
	if !allReady {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"ready": false, "checks": results})
		return
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"ready": true, "checks": results})
}
