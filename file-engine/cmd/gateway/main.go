package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func run(ctx context.Context, endpoint string, serve func(*http.Server) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	mux := runtime.NewServeMux()
	opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}

	if err := pb.RegisterFileEngineHandlerFromEndpoint(ctx, mux, endpoint, opts); err != nil {
		return err
	}

	log.Println("gRPC-Gateway listening on :8080")
	srv := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return serve(srv)
}

func main() {
	flag.Parse()
	if err := run(context.Background(), "localhost:50051", (*http.Server).ListenAndServe); err != nil {
		log.Fatal(err)
	}
}
