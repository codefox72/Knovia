.PHONY: frontend build test check

frontend:
	npm ci
	npm run build

build: frontend
	./scripts/build-wiki.sh -o wiki

test: frontend
	go test -race ./...
	npm test

check:
	go fmt ./...
	go vet ./...
