.PHONY: proto build server worker docker test

proto:
	./scripts/generate_grpc_docker.sh

build: server worker

server:
	cd cmd/file-engine && go build -o ../../bin/file-engine ./

worker:
	cd cmd/worker && go build -o ../../bin/worker ./

test:
	go test ./... -v

docker: build
	docker build -f build/docker/server.Dockerfile -t file-engine-server .
	docker build -f build/docker/worker.Dockerfile -t file-engine-worker .