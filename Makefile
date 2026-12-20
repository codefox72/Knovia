.PHONY: frontend build test check

frontend:
	npm ci
	npm run build

build: frontend
	./scripts/build-knovia.sh -o knovia

test: frontend
	go test -race -timeout 30m ./...
	npm test

check: frontend
	@files=$$(gofmt -l *.go cmd internal) || exit 1; test -z "$$files" || { echo "$$files"; exit 1; }
	go vet ./...
