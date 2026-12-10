.PHONY: frontend build test check

frontend:
	npm ci
	npm run build

build: frontend
	./scripts/build-knovia.sh -o knovia

test: frontend
	go test -race ./...
	npm test

check:
	go fmt ./...
	go vet ./...
