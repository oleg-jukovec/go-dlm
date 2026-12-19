.DEFAULT_GOAL := tests
.PHONY: deps lint coverage tests test-integration race bench docs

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

# The docs site: golds renders the package documentation into docs/
# as a static godoc-like site, the whole dependency graph browsable.
# The pages link to this module's sources through the locally
# generated source pages; those links are rewritten to the GitHub
# tree and the local pages dropped, so the published site points at
# github.com. DOCS_REF picks the tree the links point at: CI passes
# the built commit, a local run stays on master.
GOLDS_VERSION := v0.8.7
MODULE := github.com/oleg-jukovec/go-dlm
DOCS_REF ?= master
# The parent of the package page's directory under pkg/: the one-dot
# landing place when its relative links are lifted to the root.
DOCS_PKG_PARENT := $(dir $(patsubst %/,%,$(dir $(MODULE))))

docs:
	go run go101.org/golds@$(GOLDS_VERSION) -gen -dir=docs -nouses -only-list-exporteds -footer=simple -theme=auto .
	find docs -name '*.html' -print0 | xargs -0 sed -i -E \
		-e 's|(href=")[^"]*src/$(MODULE)/([^"#]+)\.html#line-([0-9]+)|\1https://$(MODULE)/blob/$(DOCS_REF)/\2#L\3|g' \
		-e 's|(href=")[^"]*src/$(MODULE)/([^"#]+)\.html(#doc)?|\1https://$(MODULE)/blob/$(DOCS_REF)/\2|g'
	rm -rf docs/src/$(MODULE)
	! grep -rq 'src/$(MODULE)/' docs
	mv docs/index.html docs/overview.html
	find docs -name '*.html' -print0 | xargs -0 \
		sed -i -E 's@(href="[^"]*)index\.html@\1overview.html@g'
	sed -E \
		-e 's@(href|src)="\.\./\.\./\.\./@\1="@g' \
		-e 's@(href|src)="\.\./\.\./@\1="pkg/@g' \
		-e 's@(href|src)="\.\./@\1="pkg/$(DOCS_PKG_PARENT)@g' \
		docs/pkg/$(MODULE).html > docs/index.html
	! grep -qE '(href|src)="\.\.\/' docs/index.html
