package proto_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

// TestProtoMirrorSync verifies that file-engine/api/proto/fileengine.proto and
// file-engine/proto/fileengine.proto remain byte-for-byte identical, matching
// the dual-path surface monitored in scripts/check-api-compatibility.sh.
func TestProtoMirrorSync(t *testing.T) {
	mirrored := []string{
		"fileengine.proto",
		"annotations.proto",
		filepath.Join("google", "api", "http.proto"),
	}

	for _, rel := range mirrored {
		primary, err := os.ReadFile(filepath.Clean(rel))
		if err != nil {
			t.Fatalf("read primary %s: %v", rel, err)
		}

		mirrorPath := filepath.Join("..", "..", "proto", rel)
		secondary, err := os.ReadFile(mirrorPath)
		if err != nil {
			t.Fatalf("read mirror %s: %v", mirrorPath, err)
		}

		if !bytes.Equal(primary, secondary) {
			t.Errorf("proto drift detected: %s != %s", rel, mirrorPath)
		}
	}
}

type expectedRPC struct {
	input           string
	output          string
	serverStreaming bool
	httpMethod      string
	httpPath        string
}

// TestFileEngineServiceContract asserts the exact RPC inventory, streaming flags,
// and grpc-gateway HTTP bindings defined in fileengine.proto.
func TestFileEngineServiceContract(t *testing.T) {
	fd := pb.File_fileengine_proto
	if fd == nil {
		t.Fatal("File_fileengine_proto descriptor is nil")
	}

	svc := fd.Services().ByName("FileEngine")
	if svc == nil {
		t.Fatal("service fileengine.FileEngine not found in descriptor")
	}

	want := map[string]expectedRPC{
		"CreateFolder": {
			input:      "CreateFolderRequest",
			output:     "CreateFolderResponse",
			httpMethod: "POST",
			httpPath:   "/v1/folders",
		},
		"InitiateUpload": {
			input:  "InitiateUploadRequest",
			output: "InitiateUploadResponse",
		},
		"CompleteUpload": {
			input:  "CompleteUploadRequest",
			output: "CompleteUploadResponse",
		},
		"GetTaskStatus": {
			input:      "TaskStatusRequest",
			output:     "TaskStatusResponse",
			httpMethod: "GET",
			httpPath:   "/v1/tasks/{task_id}",
		},
		"ListObjects": {
			input:  "ListObjectsRequest",
			output: "ListObjectsResponse",
		},
		"UploadObject": {
			input:  "UploadObjectRequest",
			output: "UploadObjectResponse",
		},
		"DownloadObject": {
			input:           "DownloadObjectRequest",
			output:          "DownloadChunk",
			serverStreaming: true,
		},
		"GetTask": {
			input:  "GetTaskRequest",
			output: "GetTaskResponse",
		},
	}

	if gotCount := svc.Methods().Len(); gotCount != len(want) {
		t.Errorf("FileEngine RPC count = %d, want %d (update contract test if adding/removing RPCs)", gotCount, len(want))
	}

	for name, spec := range want {
		assertRPCContract(t, svc, name, spec)
	}
}

func assertRPCContract(t *testing.T, svc protoreflect.ServiceDescriptor, name string, spec expectedRPC) {
	t.Helper()

	m := svc.Methods().ByName(protoreflect.Name(name))
	if m == nil {
		t.Errorf("missing expected RPC %s", name)
		return
	}
	if string(m.Input().Name()) != spec.input {
		t.Errorf("%s input = %s, want %s", name, m.Input().Name(), spec.input)
	}
	if string(m.Output().Name()) != spec.output {
		t.Errorf("%s output = %s, want %s", name, m.Output().Name(), spec.output)
	}
	if m.IsStreamingServer() != spec.serverStreaming {
		t.Errorf("%s server_streaming = %v, want %v", name, m.IsStreamingServer(), spec.serverStreaming)
	}

	assertRPCHTTPBinding(t, m, name, spec)
}

func assertRPCHTTPBinding(t *testing.T, m protoreflect.MethodDescriptor, name string, spec expectedRPC) {
	t.Helper()

	hasHTTP := proto.HasExtension(m.Options(), annotations.E_Http)
	if spec.httpPath == "" {
		if hasHTTP {
			t.Errorf("%s unexpectedly gained google.api.http annotation", name)
		}
		return
	}

	if !hasHTTP {
		t.Errorf("%s missing expected google.api.http (%s %s)", name, spec.httpMethod, spec.httpPath)
		return
	}

	rule := proto.GetExtension(m.Options(), annotations.E_Http).(*annotations.HttpRule)
	switch spec.httpMethod {
	case "POST":
		if rule.GetPost() != spec.httpPath || rule.GetBody() != "*" {
			t.Errorf("%s HTTP rule = POST %q (body=%q), want POST %q (body=\"*\")", name, rule.GetPost(), rule.GetBody(), spec.httpPath)
		}
	case "GET":
		if rule.GetGet() != spec.httpPath {
			t.Errorf("%s HTTP rule = GET %q, want GET %q", name, rule.GetGet(), spec.httpPath)
		}
	}
}

// TestWireFieldNumbersAndRoundTrip pins wire field numbers against accidental
// renumbering and verifies binary + protojson round-trip fidelity on key payloads.
func TestWireFieldNumbersAndRoundTrip(t *testing.T) {
	// Pin critical field numbers so wire compatibility cannot silently break.
	pinnedFields := map[string]map[protoreflect.FieldNumber]string{
		"CreateFolderRequest":   {1: "parent_path", 2: "folder_name", 3: "requested_by"},
		"CreateFolderResponse":  {1: "task_id", 2: "status", 3: "message"},
		"InitiateUploadRequest": {1: "target_path", 2: "filename", 3: "size", 4: "mime"},
		"CompleteUploadRequest": {1: "upload_id"},
		"TaskStatusResponse":    {1: "task_id", 2: "status", 3: "progress", 4: "message"},
		"ObjectInfo":            {1: "path", 2: "size", 3: "is_dir", 4: "modified_at", 5: "created_at", 6: "owner", 7: "group"},
		"UploadObjectRequest":   {1: "path", 2: "content"},
		"DownloadObjectRequest": {1: "path"},
		"GetTaskResponse":       {1: "task_id", 2: "status", 3: "progress", 4: "message", 5: "details"},
	}

	msgs := pb.File_fileengine_proto.Messages()
	for msgName, fields := range pinnedFields {
		assertPinnedFields(t, msgs, msgName, fields)
	}

	// Verify binary + JSON round-trip on nested Timestamp & repeated fields.
	now := timestamppb.New(time.Unix(1735689600, 0).UTC())
	orig := &pb.ListObjectsResponse{
		Items: []*pb.ObjectInfo{
			{
				Path:       "/tenants/acme/docs/report.pdf",
				Size:       4096,
				IsDir:      false,
				ModifiedAt: now,
				CreatedAt:  now,
				Owner:      "alice",
				Group:      "engineering",
			},
		},
	}

	assertListObjectsRoundTrip(t, orig)
}

func assertPinnedFields(t *testing.T, msgs protoreflect.MessageDescriptors, msgName string, fields map[protoreflect.FieldNumber]string) {
	t.Helper()

	md := msgs.ByName(protoreflect.Name(msgName))
	if md == nil {
		t.Fatalf("message %s missing from descriptor", msgName)
	}
	for num, wantName := range fields {
		fd := md.Fields().ByNumber(num)
		if fd == nil {
			t.Errorf("%s field #%d = <nil>, want %s", msgName, num, wantName)
			continue
		}
		if gotName := string(fd.Name()); gotName != wantName {
			t.Errorf("%s field #%d = %s, want %s", msgName, num, gotName, wantName)
		}
	}
}

func assertListObjectsRoundTrip(t *testing.T, orig *pb.ListObjectsResponse) {
	t.Helper()

	wire, err := proto.Marshal(orig)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	var fromWire pb.ListObjectsResponse
	if err := proto.Unmarshal(wire, &fromWire); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}
	if !proto.Equal(orig, &fromWire) {
		t.Errorf("binary round-trip mismatch: got %+v, want %+v", &fromWire, orig)
	}

	jsonBytes, err := protojson.Marshal(orig)
	if err != nil {
		t.Fatalf("protojson.Marshal: %v", err)
	}
	var fromJSON pb.ListObjectsResponse
	if err := protojson.Unmarshal(jsonBytes, &fromJSON); err != nil {
		t.Fatalf("protojson.Unmarshal: %v", err)
	}
	if !proto.Equal(orig, &fromJSON) {
		t.Errorf("protojson round-trip mismatch: got %+v, want %+v", &fromJSON, orig)
	}
}
