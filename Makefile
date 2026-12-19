.DEFAULT_GOAL := tests
.PHONY: deps lint coverage tests test-integration race bench

deps:
	go mod download
	tt rocks install dlm 0.1.0 --server=https://oleg-jukovec.github.io/dlm/

lint:
	golangci-lint run --build-tags=integration ./...
	golangci-lint fmt --diff ./...

coverage:
	go test -tags=integration -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out
	go tool cover -func=coverage.out | awk '/^total:/ { gsub(/%/, "", $$NF); if ($$NF + 0 < 90) { print "coverage " $$NF "% is below the 90% floor"; exit 1 } }'

tests:
	go test ./...

# The integration suite sits behind the integration build tag, so the
# tests and race gates stay cluster-free; this target and the coverage
# gate run it. -count=1: the suite boots real infrastructure, a cached
# green is a green that never ran it.
test-integration:
	go test -tags=integration -count=1 ./...

race:
	go test -race ./...

bench:
	go test -run='^$$' -bench=. -benchmem ./...
