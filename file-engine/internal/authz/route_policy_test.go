package authz

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func TestRoutePolicyRPCInventory(t *testing.T) {
	service := pb.File_fileengine_proto.Services().ByName("FileEngine")
	methods := service.Methods()
	if len(rpcPolicies) != methods.Len() {
		t.Fatalf("%d policies for %d RPCs", len(rpcPolicies), methods.Len())
	}
	for n := 0; n < methods.Len(); n++ {
		method := methods.Get(n)
		full := "/" + string(service.FullName()) + "/" + string(method.Name())
		policy := rpcPolicies[full]
		if method.IsStreamingClient() || !policy.valid(method.IsStreamingServer()) {
			t.Errorf("missing or incompatible authorization policy for %s", full)
		}
		input, err := protoregistry.GlobalTypes.FindMessageByName(method.Input().FullName())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ExtractPath(input.New().Interface()); err != nil {
			t.Errorf("%s has no usable path extractor: %v", full, err)
		}
	}
}

func TestRoutePolicyRejectsInvalidRules(t *testing.T) {
	for _, policy := range []rpcPolicy{
		{},
		{scope: tenantRPC},
		{permission: auth.PermRead},
		{scope: tenantRPC, permission: "unknown"},
		{scope: authenticatedRPC, permission: auth.PermRead, serverStream: true},
	} {
		if policy.valid(false) {
			t.Errorf("invalid unary policy accepted: %+v", policy)
		}
	}
}
