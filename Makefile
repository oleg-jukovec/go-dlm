.DEFAULT_GOAL := tests
.PHONY: deps lint coverage tests race

deps:
	go mod download

lint:
	golangci-lint run ./...
	golangci-lint fmt --diff ./...

coverage:
	go test -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

tests:
	go test ./...

race:
	go test -race ./...
