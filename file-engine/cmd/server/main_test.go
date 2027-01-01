package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func TestDemoRPCResponses(t *testing.T) {
	s := &server{}
	for _, tc := range []struct {
		name string
		call func(context.Context) (proto.Message, error)
		want proto.Message
	}{
		{name: "CreateFolder", call: func(ctx context.Context) (proto.Message, error) {
			return s.CreateFolder(ctx, &pb.CreateFolderRequest{FolderName: "example"})
		}, want: &pb.CreateFolderResponse{TaskId: "tsk_stub_1", Status: "queued", Message: "queued"}},
		{name: "InitiateUpload", call: func(ctx context.Context) (proto.Message, error) {
			return s.InitiateUpload(ctx, &pb.InitiateUploadRequest{Filename: "example.txt"})
		}, want: &pb.InitiateUploadResponse{UploadId: "upl_stub_1", UploadUrl: "https://storage.example/upload/upl_stub_1"}},
		{name: "CompleteUpload", call: func(ctx context.Context) (proto.Message, error) {
			return s.CompleteUpload(ctx, &pb.CompleteUploadRequest{UploadId: "upl_stub_1"})
		}, want: &pb.CompleteUploadResponse{TaskId: "tsk_upload_1", Status: "queued"}},
		{name: "GetTask", call: func(ctx context.Context) (proto.Message, error) {
			return s.GetTask(ctx, &pb.GetTaskRequest{TaskId: "requested-task"})
		}, want: &pb.GetTaskResponse{TaskId: "requested-task", Status: "completed", Progress: 100, Message: "done"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.call(t.Context())
			if err != nil || !proto.Equal(got, tc.want) {
				t.Fatalf("demo RPC response=%v, error=%v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestDemoServerProcess(_ *testing.T) {
	if os.Getenv("FSM_DEMO_SERVER_TEST") != "1" {
		return
	}
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(guard)
	// main owns command-line parsing. Isolate it from the test runner's flags.
	flag.CommandLine = flag.NewFlagSet("demo-server", flag.ExitOnError)
	os.Args = []string{"demo-server", "-grpc", os.Getenv("FSM_DEMO_SERVER_ADDR")}
	main()
}

func demoCommand(t *testing.T, ctx context.Context, address string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestDemoServerProcess$"}
	if dir := flag.Lookup("test.gocoverdir"); dir != nil && dir.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+dir.Value.String())
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = append(os.Environ(), "FSM_DEMO_SERVER_TEST=1", "FSM_DEMO_SERVER_ADDR="+address)
	return cmd
}

func TestDemoServerListenFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	output, err := demoCommand(t, ctx, listener.Addr().String()).CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !bytes.Contains(output, []byte("failed to listen:")) {
		t.Fatalf("listen failure exit=%v, output=%s", err, output)
	}
}

func TestDemoServerServesAndStopsOnSignals(t *testing.T) {
	for _, stop := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(stop.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			// Let the child bind an ephemeral port directly so nothing can claim it first.
			cmd := demoCommand(t, ctx, "127.0.0.1:0")
			stderr, err := cmd.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			addresses := make(chan string, 1)
			done := make(chan error, 1)
			go func() {
				reader := bufio.NewReader(stderr)
				line, _ := reader.ReadString('\n')
				output.WriteString(line)
				_, address, _ := strings.Cut(line, "gRPC server listening on ")
				addresses <- strings.TrimSpace(address)
				_, _ = io.Copy(&output, reader)
				done <- cmd.Wait()
			}()
			address := <-addresses
			if address == "" {
				cancel()
				waitErr := <-done
				t.Fatalf("demo did not report a listen address: process exit=%v, output=%s", waitErr, output.String())
			}
			conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				cancel()
				waitErr := <-done
				t.Fatalf("create demo client: %v; process exit=%v", err, waitErr)
			}
			defer func() { _ = conn.Close() }()
			// Confirm readiness with an RPC after learning the bound address.
			response, err := pb.NewFileEngineClient(conn).CreateFolder(ctx, &pb.CreateFolderRequest{FolderName: "example"}, grpc.WaitForReady(true))
			if err != nil || response.GetTaskId() != "tsk_stub_1" {
				cancel()
				waitErr := <-done
				t.Fatalf("demo RPC=%v, error=%v, process exit=%v, output=%s", response, err, waitErr, output.String())
			}
			ticker := time.NewTicker(25 * time.Millisecond)
			defer ticker.Stop()
			for {
				if err := cmd.Process.Signal(stop); err != nil && !errors.Is(err, os.ErrProcessDone) {
					cancel()
					waitErr := <-done
					t.Fatalf("sending %s: %v; process exit=%v", stop, err, waitErr)
				}
				select {
				case err := <-done:
					if err != nil || !strings.Contains(output.String(), "shutting down") {
						t.Fatalf("demo shutdown exit=%v, output=%s", err, output.String())
					}
					return
				case <-ctx.Done():
					err := <-done
					t.Fatalf("demo did not stop after %s: %v: %s", stop, err, output.String())
				case <-ticker.C:
				}
			}
		})
	}
}
