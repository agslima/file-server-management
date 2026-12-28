package server

import (
	"net/http"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type routeClass uint8

const (
	publicRoute routeClass = iota + 1
	tenantRoute
	adminRoute
)

// The gateway authenticates callers, then dispatches to the RPC's own policy.
// Never mount the whole gateway as a fallback for unknown HTTP routes.
var gatewayRPC = map[string]string{
	"POST /v1/folders":        pb.FileEngine_CreateFolder_FullMethodName,
	"GET /v1/tasks/{task_id}": pb.FileEngine_GetTaskStatus_FullMethodName,
}

// Require an explicit class at registration. Resource-aware handlers retain
// their own authorization checks, audit attribution and error envelopes.
type routeMux struct {
	mux     *http.ServeMux
	classes map[string]routeClass
}

func (m *routeMux) HandleFunc(pattern string, class routeClass, handler http.HandlerFunc) {
	switch class {
	case publicRoute:
		if pattern != "/healthz" && pattern != "/readyz" && pattern != "/metrics" {
			panic("unexpected public route: " + pattern)
		}
	case tenantRoute, adminRoute:
		// These handlers enforce membership or administrator privileges.
	default:
		panic("unclassified HTTP route: " + pattern)
	}
	m.mux.HandleFunc(pattern, handler)
	m.classes[pattern] = class
}
