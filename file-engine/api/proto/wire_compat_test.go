package proto_test

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

// TestAllProtoMessagesRoundTrip dynamically instantiates every message in
// fileengine.proto, populates scalar fields, and verifies binary + JSON round-trips.
// Cognitive complexity: 3 (well below 15).
func TestAllProtoMessagesRoundTrip(t *testing.T) {
	msgs := pb.File_fileengine_proto.Messages()
	for i := 0; i < msgs.Len(); i++ {
		md := msgs.Get(i)
		if md.IsMapEntry() {
			continue
		}

		t.Run(string(md.Name()), func(t *testing.T) {
			assertMessageRoundTrip(t, md)
		})
	}
}

// assertMessageRoundTrip verifies binary and JSON serialization round-trips for md.
// Cognitive complexity: 0.
func assertMessageRoundTrip(t *testing.T, md protoreflect.MessageDescriptor) {
	t.Helper()

	orig := dynamicpb.NewMessage(md)
	populateSampleScalars(orig)

	assertBinaryRoundTrip(t, md, orig)
	assertJSONRoundTrip(t, md, orig)
}

// assertBinaryRoundTrip verifies wire-format marshal/unmarshal equality.
// Cognitive complexity: 3.
func assertBinaryRoundTrip(t *testing.T, md protoreflect.MessageDescriptor, orig *dynamicpb.Message) {
	t.Helper()

	wire, err := proto.Marshal(orig)
	if err != nil {
		t.Fatalf("binary marshal failed for %s: %v", md.FullName(), err)
	}

	decoded := dynamicpb.NewMessage(md)
	if err := proto.Unmarshal(wire, decoded); err != nil {
		t.Fatalf("binary unmarshal failed for %s: %v", md.FullName(), err)
	}

	if !proto.Equal(orig, decoded) {
		t.Errorf("binary round-trip mismatch for %s", md.FullName())
	}
}

// assertJSONRoundTrip verifies protojson marshal/unmarshal equality.
// Cognitive complexity: 3.
func assertJSONRoundTrip(t *testing.T, md protoreflect.MessageDescriptor, orig *dynamicpb.Message) {
	t.Helper()

	jsonBytes, err := protojson.Marshal(orig)
	if err != nil {
		t.Fatalf("protojson marshal failed for %s: %v", md.FullName(), err)
	}

	jsonDecoded := dynamicpb.NewMessage(md)
	if err := protojson.Unmarshal(jsonBytes, jsonDecoded); err != nil {
		t.Fatalf("protojson unmarshal failed for %s: %v", md.FullName(), err)
	}

	if !proto.Equal(orig, jsonDecoded) {
		t.Errorf("protojson round-trip mismatch for %s", md.FullName())
	}
}

func populateSampleScalars(msg *dynamicpb.Message) {
	fields := msg.Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.IsList() || fd.IsMap() || fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
			continue
		}
		switch fd.Kind() {
		case protoreflect.StringKind:
			msg.Set(fd, protoreflect.ValueOfString("tenant-a/sample"))
		case protoreflect.BoolKind:
			msg.Set(fd, protoreflect.ValueOfBool(true))
		case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
			msg.Set(fd, protoreflect.ValueOfInt32(42))
		case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
			msg.Set(fd, protoreflect.ValueOfInt64(1024))
		case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
			msg.Set(fd, protoreflect.ValueOfUint32(7))
		case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
			msg.Set(fd, protoreflect.ValueOfUint64(2048))
		case protoreflect.BytesKind:
			msg.Set(fd, protoreflect.ValueOfBytes([]byte("payload")))
		}
	}
}
