DATABASE_URL ?= postgres://jamgram:jamgram@localhost:5433/jamgram?sslmode=disable
TEST_DATABASE_URL ?= postgres://jamgram:jamgram@localhost:5433/jamgram_test?sslmode=disable

.PHONY: db run test build

db:
	docker compose up -d --wait postgres
	docker compose exec -T postgres psql -U jamgram -tc "SELECT 1 FROM pg_database WHERE datname='jamgram_test'" | grep -q 1 || docker compose exec -T postgres createdb -U jamgram jamgram_test

run:
	DATABASE_URL='$(DATABASE_URL)' DEV_FIXED_CODE=12345 TURN_HOST=10.0.2.2 TURN_SECRET=dev-turn-secret go run ./cmd/server

test:
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race -count=1 ./...

build:
	go build -o bin/server ./cmd/server
