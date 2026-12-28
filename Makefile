.PHONY: build test race lint fuzz bench check

build:
	go build -o bin/hazinadb ./cmd/hazinadb

test:
	go test ./...

race:
	go test -race ./...

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...

# Each target runs on its own because go test accepts one fuzz target at a time.
fuzz:
	go test -run '^$$' -fuzz FuzzValidate -fuzztime 20s ./internal/btree
	go test -run '^$$' -fuzz FuzzRoundTrip -fuzztime 20s ./internal/tuple
	go test -run '^$$' -fuzz 'FuzzDecode$$' -fuzztime 20s ./internal/tuple
	go test -run '^$$' -fuzz FuzzDecodeDefinition -fuzztime 20s ./internal/table
	go test -run '^$$' -fuzz FuzzParse -fuzztime 20s ./internal/sql

bench:
	go test -run '^$$' -bench . -benchmem ./...

check: lint race
