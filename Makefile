.PHONY: frontend build test check

GO_TEST_TIMEOUT ?= 60m

frontend:
	npm ci
	npm run build

build: frontend
	./scripts/build-knovia.sh -o knovia

test: frontend
	go test -race -timeout $(GO_TEST_TIMEOUT) ./...
	npm test

check: frontend
	@files=$$(gofmt -l *.go cmd internal) || exit 1; test -z "$$files" || { echo "$$files"; exit 1; }
	go vet ./...
