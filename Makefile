.PHONY: db-up db-down build test vet fmt migrate bootstrap run docker-build

DATABASE_URL ?= postgres://commons:commons_dev_pw@localhost:5432/agent_commons?sslmode=disable

db-up:
	docker compose up -d postgres

db-down:
	docker compose down

build:
	go build -o bin/agent-commons ./cmd/agent-commons
	go build -o bin/ac ./cmd/ac

test:
	go test -race -v ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

migrate:
	go run ./cmd/agent-commons migrate

bootstrap:
	go run ./cmd/agent-commons bootstrap --email admin@example.com --workspace main --project first-project

run:
	go run ./cmd/agent-commons serve

docker-build:
	docker compose build api
