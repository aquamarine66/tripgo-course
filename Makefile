# Переменные окружения берём из .env, который создаёт `tripgoctl environment start`.
# Адреса и порты здесь не хардкодим: у каждого своё окружение.
-include .env
export

MIGRATIONS_DIR := migrations

.PHONY: generate migrate migrate-down migrate-status run build test test-integration lint tidy check-db-url

## generate: кодогенерация по OpenAPI, protobuf и мокам gomock
generate:
	mkdir -p internal/generated /tmp/tripgo-protoc-bin
	go tool oapi-codegen -config contracts/openapi/oapi-codegen.yaml contracts/openapi/trip-service.openapi.yaml
	go build -o /tmp/tripgo-protoc-bin/protoc-gen-go google.golang.org/protobuf/cmd/protoc-gen-go
	go build -o /tmp/tripgo-protoc-bin/protoc-gen-go-grpc google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="/tmp/tripgo-protoc-bin:$$PATH" protoc \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		-I contracts/proto \
		contracts/proto/trip/v1/trip_service.proto
	PATH="/tmp/tripgo-protoc-bin:$$PATH" protoc \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/aquamarine66/tripgo-course/internal/generated/push/v1 \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/aquamarine66/tripgo-course/internal/generated/push/v1 \
		-I contracts/proto \
		contracts/proto/push/v1/push.proto
	go generate ./internal/...

## migrate: накатить все миграции
migrate: check-db-url
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" up

## migrate-down: откатить последнюю миграцию
migrate-down: check-db-url
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" down

## migrate-status: статус миграций
migrate-status: check-db-url
	go tool goose -dir $(MIGRATIONS_DIR) postgres "$(DATABASE_URL)" status

## run: запустить сервис локально
run: generate
	go run ./cmd/trip-service

## build: собрать бинарь в bin/
build: generate
	mkdir -p bin
	go build -o bin/trip-service ./cmd/trip-service

## test: все unit-тесты с -race и выводом итогового покрытия domain и usecase
test: generate
	go test -race -coverpkg=./internal/domain/...,./internal/usecase/... -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | grep -E '(internal/domain|internal/usecase|total:)'
	@rm -f coverage.out

## test-integration: интеграционные тесты репозитория и kafka на реальном PostgreSQL и Redpanda
test-integration: check-db-url
	go test -race -count=1 -tags=integration -v ./internal/repository/... ./internal/infra/kafka/...

## lint: golangci-lint
lint:
	golangci-lint run ./...

tidy:
	go mod tidy

check-db-url:
	@test -n "$(DATABASE_URL)" || { echo "DATABASE_URL is not set: run 'tripgoctl environment start' or 'cp .env.example .env'"; exit 1; }
