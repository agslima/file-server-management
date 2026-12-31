//go:build api_contract_live

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

// Run only against the disposable OIDC Compose profile, never a deployed service.
func TestLiveSDKContract(t *testing.T) {
	token := os.Getenv("FSM_LIVE_TOKEN")
	if token == "" {
		t.Fatal("disposable OIDC token is required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	auth := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	invalid := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer invalid")
	c, err := NewGRPCClient("127.0.0.1:50051", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	h := NewHTTPClient("http://127.0.0.1:8080", token)

	// A new RPC requires an explicit supported/unsupported classification.
	expected := map[string]bool{
		"CreateFolder": true, "GetTaskStatus": true, "ListObjects": true,
		"UploadObject": true, "DownloadObject": true, "GetTask": false,
		"InitiateUpload": false, "CompleteUpload": false,
	}
	methods := pb.FileEngine_ServiceDesc.Methods
	streams := pb.FileEngine_ServiceDesc.Streams
	if len(methods)+len(streams) != len(expected) {
		t.Fatal("RPC inventory changed; classify and extend the live contract")
	}
	for _, m := range methods {
		if _, ok := expected[m.MethodName]; !ok {
			t.Fatalf("unclassified RPC %s", m.MethodName)
		}
	}
	for _, s := range streams {
		if s.StreamName != "DownloadObject" || !s.ServerStreams || s.ClientStreams {
			t.Fatalf("unexpected stream contract: %s", s.StreamName)
		}
	}

	ready, err := h.Readyz(ctx)
	if err != nil {
		t.Fatalf("readiness request failed: %v", err)
	}
	if !ready.Ready {
		t.Fatal("readiness response reported ready=false")
	}
	const parent = "/tenants/acme/projects"
	const folder = parent + "/e23-sdk-contract"
	task, err := c.CreateFolder(auth, &pb.CreateFolderRequest{
		ParentPath: parent, FolderName: "e23-sdk-contract", RequestedBy: "forged-sdk-actor",
	})
	if err != nil {
		t.Fatalf("CreateFolder request failed: %v", err)
	}
	if task == nil {
		t.Fatal("CreateFolder returned a nil response")
	}
	if task.GetTaskId() == "" {
		t.Fatal("CreateFolder returned an empty task ID")
	}
	if task.GetStatus() != "queued" {
		t.Fatalf("CreateFolder status=%q, want queued", task.GetStatus())
	}
	for {
		result, err := c.GetTaskStatus(auth, &pb.TaskStatusRequest{TaskId: task.GetTaskId()})
		if err != nil {
			t.Fatalf("GetTaskStatus request failed: %v", err)
		}
		if result == nil {
			t.Fatal("GetTaskStatus returned a nil response")
		}
		if result.GetTaskId() != task.GetTaskId() {
			t.Fatalf("GetTaskStatus task ID=%q, want %q", result.GetTaskId(), task.GetTaskId())
		}
		if result.GetStatus() == "success" && result.GetProgress() == 100 {
			break
		}
		if (result.GetStatus() != "queued" && result.GetStatus() != "running") || result.GetProgress() != 0 {
			t.Fatalf("unexpected task status/progress: %s/%d", result.GetStatus(), result.GetProgress())
		}
		select {
		case <-ctx.Done():
			t.Fatal("task did not complete within fixture deadline")
		case <-time.After(100 * time.Millisecond):
		}
	}
	if result, err := c.GetTaskStatus(auth, &pb.TaskStatusRequest{TaskId: "e23-unknown"}); status.Code(err) != codes.NotFound || result != nil {
		t.Fatalf("unknown task: %v", err)
	}
	taskPath := "/v1/tasks/" + url.PathEscape(task.GetTaskId())
	gateway := contractHTTP(t, ctx, token, http.MethodGet, taskPath, "", nil, http.StatusOK)
	var gatewayTask struct {
		TaskID       string `json:"taskId"`
		LegacyTaskID string `json:"task_id"`
		Status       string `json:"status"`
	}
	if err := json.Unmarshal(gateway, &gatewayTask); err != nil {
		t.Fatalf("decode gateway task response: %v", err)
	}
	if (gatewayTask.TaskID != task.GetTaskId() && gatewayTask.LegacyTaskID != task.GetTaskId()) || gatewayTask.Status != "success" {
		t.Fatalf("gateway task response=%+v, want task ID %q and status success", gatewayTask, task.GetTaskId())
	}
	contractHTTP(t, ctx, token, http.MethodGet, "/v1/tasks/e23-unknown", "", nil, http.StatusNotFound)
	contractHTTP(t, ctx, token, http.MethodPost, taskPath, "", nil, http.StatusMethodNotAllowed)
	contractHTTP(t, ctx, token, http.MethodGet, "/v1/objects", "", nil, http.StatusNotFound)
	contractHTTP(t, ctx, token, http.MethodPost, "/v1/folders", "", []byte(`{"parentPath":"/tenants/acme/projects","folderName":"e23-gateway","requestedBy":"forged-sdk-actor"}`), http.StatusOK)

	path := folder + "/grpc.txt"
	payload := []byte("E2.3 SDK contract")
	upload, err := c.client.UploadObject(metadata.AppendToOutgoingContext(auth, "x-idempotency-key", "e23-grpc"), &pb.UploadObjectRequest{Path: path, Content: payload})
	if err != nil {
		t.Fatalf("UploadObject request failed: %v", err)
	}
	if upload == nil {
		t.Fatal("UploadObject returned a nil response")
	}
	if !upload.GetSuccess() {
		t.Fatal("UploadObject returned success=false")
	}
	list, err := c.client.ListObjects(auth, &pb.ListObjectsRequest{Prefix: folder})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list.GetItems() {
		if strings.TrimPrefix(item.GetPath(), "/") == strings.TrimPrefix(path, "/") && item.GetSize() == int64(len(payload)) {
			found = true
		}
	}
	if !found {
		t.Fatal("uploaded object missing from list")
	}
	stream, err := c.client.DownloadObject(auth, &pb.DownloadObjectRequest{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	var downloaded bytes.Buffer
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		downloaded.Write(chunk.GetData())
	}
	if !bytes.Equal(downloaded.Bytes(), payload) {
		t.Fatal("gRPC download bytes differ")
	}
	downloadPath := "/v1/objects:download?path=" + url.QueryEscape(path)
	if got := contractHTTP(t, ctx, token, http.MethodGet, downloadPath, "", nil, http.StatusOK); !bytes.Equal(got, payload) {
		t.Fatal("native download bytes differ")
	}

	directPath := folder + "/direct.txt"
	contractHTTP(t, ctx, token, http.MethodPost, "/v1/objects:upload?path="+url.QueryEscape(directPath), "e23-direct", payload, http.StatusCreated)
	if got := contractHTTP(t, ctx, token, http.MethodGet, "/v1/objects:download?path="+url.QueryEscape(directPath), "", nil, http.StatusOK); !bytes.Equal(got, payload) {
		t.Fatal("direct upload bytes differ")
	}

	// A real session and real task distinguish unsupported RPCs from unknown IDs.
	nativePath := folder + "/native.txt"
	initBody, err := json.Marshal(map[string]string{"path": nativePath})
	if err != nil {
		t.Fatal(err)
	}
	var session UploadInitiateResponse
	for range 2 {
		body := contractHTTP(t, ctx, token, http.MethodPost, "/v1/uploads:initiate", "e23-init", initBody, http.StatusOK)
		var got UploadInitiateResponse
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode initiation response: %v", err)
		}
		if got.UploadID == "" || got.TargetPath != nativePath || got.StagingToken != got.UploadID || got.UploadURL != "/v1/uploads/"+got.UploadID+":chunk" {
			t.Fatalf("initiation response: upload ID=%q, target path=%q (want %q), staging token matches upload ID=%t, upload URL=%q (want %q)",
				got.UploadID, got.TargetPath, nativePath, got.StagingToken == got.UploadID, got.UploadURL, "/v1/uploads/"+got.UploadID+":chunk")
		}
		if session.UploadID != "" && session.UploadID != got.UploadID {
			t.Fatal("keyed initiation allocated a second session")
		}
		session = got
	}
	stubs := []struct {
		name string
		call func(context.Context) (bool, error)
	}{
		{"InitiateUpload", func(ctx context.Context) (bool, error) {
			r, err := c.client.InitiateUpload(ctx, &pb.InitiateUploadRequest{TargetPath: nativePath, Filename: "native.txt", Size: int64(len(payload)), Mime: "text/plain"})
			return r != nil, err
		}},
		{"CompleteUpload", func(ctx context.Context) (bool, error) {
			r, err := c.client.CompleteUpload(ctx, &pb.CompleteUploadRequest{UploadId: session.UploadID})
			return r != nil, err
		}},
		{"GetTask", func(ctx context.Context) (bool, error) {
			r, err := c.client.GetTask(ctx, &pb.GetTaskRequest{TaskId: task.GetTaskId()})
			return r != nil, err
		}},
	}
	for _, stub := range stubs {
		for _, caller := range []struct {
			ctx  context.Context
			want codes.Code
		}{{ctx, codes.Unauthenticated}, {invalid, codes.Unauthenticated}, {auth, codes.Unimplemented}} {
			hasResponse, err := stub.call(caller.ctx)
			if status.Code(err) != caller.want || hasResponse {
				t.Fatalf("%s: got %v, want %v, response=%t", stub.name, status.Code(err), caller.want, hasResponse)
			}
		}
	}
	legacyBody, err := json.Marshal(map[string]string{"uploadId": session.UploadID})
	if err != nil {
		t.Fatal(err)
	}
	contractHTTP(t, ctx, token, http.MethodPost, "/v1/uploads/complete", "", legacyBody, http.StatusNotFound)
	if err := h.UploadChunk(ctx, session.UploadID, 0, payload); err != nil {
		t.Fatal(err)
	}
	if err := h.UploadChunk(ctx, session.UploadID, 0, payload); err == nil {
		t.Fatal("duplicate offset unexpectedly accepted")
	} else if apiErr, ok := AsAPIError(err); !ok || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate offset: %v", err)
	}
	completePath := "/v1/uploads/" + url.PathEscape(session.UploadID) + ":complete"
	var checksum string
	for range 2 {
		body := contractHTTP(t, ctx, token, http.MethodPost, completePath, "e23-complete", nil, http.StatusOK)
		var got UploadCompleteResponse
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode completion response: %v", err)
		}
		if got.Status != "completed" || got.ScanStatus != "clean" || got.Path != nativePath || got.UploadID != session.UploadID || got.Checksum == "" {
			t.Fatalf("completion response=%+v, want status completed, scan status clean, path %q, upload ID %q and nonempty checksum", got, nativePath, session.UploadID)
		}
		if checksum != "" && checksum != got.Checksum {
			t.Fatal("keyed completion changed checksum")
		}
		checksum = got.Checksum
	}
	if got := contractHTTP(t, ctx, token, http.MethodGet, "/v1/objects:download?path="+url.QueryEscape(nativePath), "", nil, http.StatusOK); !bytes.Equal(got, payload) {
		t.Fatal("resumable upload bytes differ")
	}
	// Thin helpers do not carry keys; invoke once only.
	thin, err := h.InitiateUpload(ctx, folder+"/thin.txt")
	if err != nil {
		t.Fatalf("thin initiation request failed: %v", err)
	}
	if thin.UploadID == "" {
		t.Fatal("thin initiation returned an empty upload ID")
	}
	if err := h.UploadChunk(ctx, thin.UploadID, 0, payload); err != nil {
		t.Fatal(err)
	}
	completed, err := h.CompleteUpload(ctx, thin.UploadID)
	if err != nil {
		t.Fatalf("thin completion request failed: %v", err)
	}
	if completed.Status != "completed" || completed.UploadID != thin.UploadID {
		t.Fatalf("thin completion response=%+v, want status completed and upload ID %q", completed, thin.UploadID)
	}
	t.Log("SDK_CONTRACT_OK: supported RPCs, stub/auth matrix, gateway and native lifecycle")
}

func contractHTTP(t *testing.T, ctx context.Context, token, method, path, key string, body []byte, want int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:8080"+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		if strings.HasPrefix(path, "/v1/objects:upload?") {
			req.Header.Set("Content-Type", "application/octet-stream")
		} else {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if key != "" {
		req.Header.Set("X-Idempotency-Key", key)
	}
	h := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := h.Do(req) // #nosec G107 G704 -- Fixed loopback disposable fixture.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s: got HTTP %d, want %d, read error %v", method, path, resp.StatusCode, want, err)
	}
	return data
}
