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

bench:
	go test -run '^$$' -bench . -benchmem ./...

check: lint race
