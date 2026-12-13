.PHONY: help init build test run-api run-worker run-py-worker run-mock-ats docker-up docker-down discover export wipe

help:
	@echo "Jobber — Local-First Job Search & Application Agent"
	@echo "  make init          Copy .env.example & config/*.example.yaml if missing"
	@echo "  make build         Build Go API, Go Worker, and Go CLI binaries into ./bin"
	@echo "  make test          Run Go and Python test suites"
	@echo "  make docker-up     Start PostgreSQL (pgvector) and Temporal via Docker Compose"
	@echo "  make docker-down   Stop Docker Compose services"
	@echo "  make run-api       Start Go API + Web Dashboard on http://127.0.0.1:8080"
	@echo "  make run-worker    Start Go Discovery/Policy/Mail Worker"
	@echo "  make run-py-worker Start Python Headed Browser & QA Worker on host"
	@echo "  make run-mock-ats  Start Local Mock ATS server for safe dry-run testing"
	@echo "  make wipe          Export CSV backup and wipe all local data"

init:
	@test -f .env || cp .env.example .env
	@test -f config/profile.yaml || cp config/profile.example.yaml config/profile.yaml
	@test -f config/rules.yaml || cp config/rules.example.yaml config/rules.yaml
	@echo "Initialized .env, config/profile.yaml, and config/rules.yaml"

build:
	cd go && go build -o ../bin/jobber-api ./cmd/api
	cd go && go build -o ../bin/jobber-worker ./cmd/worker
	cd go && go build -o ../bin/jobber ./cmd/cli

test:
	cd go && go test -v ./...

docker-up:
	docker compose up -d

docker-down:
	docker compose down

run-api:
	cd go && go run ./cmd/api

run-worker:
	cd go && go run ./cmd/worker

run-py-worker:
	python -m worker.server

run-mock-ats:
	python -m testdata.mock_ats.server

discover:
	cd go && go run ./cmd/cli discover

export:
	cd go && go run ./cmd/cli export --format=xlsx --out=./data/applications.xlsx

wipe:
	cd go && go run ./cmd/cli wipe --export-first
