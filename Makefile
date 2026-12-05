.PHONY: run build generate lint test test-integration mutation migrate migrate-down migrate-status docker-build docker-run

DOCKER_IMAGE ?= tripgo:lab1
DOCKER_PORT ?= 8080
DOCKER_GRPC_PORT ?= 9091
GREMLINS ?= github.com/go-gremlins/gremlins/cmd/gremlins@v0.6.0

run:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env.example; . ./.env; set +a; go run ./cmd/trip-service

build:
	go build -o bin/trip-service ./cmd/trip-service

docker-build:
	docker build -f deploy/Dockerfile -t $(DOCKER_IMAGE) .

docker-run:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env.example; . ./.env; set +a; \
	container_url() { printf '%s' "$$1" | sed -E 's@^(https?://)(localhost|127\.0\.0\.1|\[::1\])([:/]|$$)@\1host.docker.internal\3@'; }; \
	container_addr() { printf '%s' "$$1" | sed -E 's@(^|,)(localhost|127\.0\.0\.1|\[::1\]):@\1host.docker.internal:@g'; }; \
	DATABASE_URL=$$(printf '%s' "$$DATABASE_URL" | sed 's/@localhost:/@host.docker.internal:/; s/@127\.0\.0\.1:/@host.docker.internal:/'); \
	PUSH_HTTP_URL=$$(container_url "$$PUSH_HTTP_URL"); \
	PUSH_GRPC_ADDR=$$(container_addr "$$PUSH_GRPC_ADDR"); \
	BROKER_BROKERS=$$(container_addr "$$BROKER_BROKERS"); \
	OTEL_EXPORTER_OTLP_ENDPOINT=$$(container_url "$$OTEL_EXPORTER_OTLP_ENDPOINT"); \
	set --; if [ "$$(uname -s)" = Linux ]; then set -- --add-host=host.docker.internal:host-gateway; fi; \
	docker run --rm --read-only "$$@" -p 127.0.0.1:$(DOCKER_PORT):8080 -p 127.0.0.1:$(DOCKER_GRPC_PORT):9091 \
		--env-file .env.example --env-file .env \
		-e HTTP_ADDR=:8080 -e GRPC_ADDR=:9091 -e DATABASE_URL -e PUSH_HTTP_URL -e PUSH_GRPC_ADDR \
		-e BROKER_BROKERS -e BROKER_LOOPBACK_HOST=host.docker.internal -e OTEL_EXPORTER_OTLP_ENDPOINT $(DOCKER_IMAGE)

PROTOC ?= protoc

generate:
	$(PROTOC) -I contracts/proto --plugin=protoc-gen-go="$(shell go tool -n protoc-gen-go)" --plugin=protoc-gen-go-grpc="$(shell go tool -n protoc-gen-go-grpc)" --go_out=internal/generated --go_opt=paths=source_relative --go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	go tool oapi-codegen -config oapi-codegen.yaml contracts/openapi/trip-service.openapi.yaml
	go generate ./...

lint:
	golangci-lint run ./...

test:
	go test -race -count=1 -coverprofile=coverage.out -coverpkg=./internal/usecase/...,./internal/domain/... ./...
	@echo "coverage of internal/usecase and internal/domain:"
	@go tool cover -func=coverage.out | tail -1

mutation:
	go clean -testcache
	go run $(GREMLINS) unleash --invert-logical --timeout-coefficient 10 ./internal/domain
	go clean -testcache
	go run $(GREMLINS) unleash --invert-logical --timeout-coefficient 10 ./internal/usecase

test-integration:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env.example; . ./.env; set +a; go test -race -count=1 -tags integration ./internal/repository/... ./internal/consumer/... ./internal/container/... ./internal/infra/kafka/...

migrate:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env; set +a; GOOSE_DRIVER=postgres GOOSE_DBSTRING="$$DATABASE_URL" go tool goose -dir migrations up

migrate-down:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env; set +a; GOOSE_DRIVER=postgres GOOSE_DBSTRING="$$DATABASE_URL" go tool goose -dir migrations down

migrate-status:
	@test -f .env || { echo 'Run tripgoctl environment start first: .env is missing' >&2; exit 1; }
	@set -a; . ./.env; set +a; GOOSE_DRIVER=postgres GOOSE_DBSTRING="$$DATABASE_URL" go tool goose -dir migrations status
