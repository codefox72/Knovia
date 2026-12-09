.PHONY: frontend build test check

frontend:
	npm ci
	npm run build

build: frontend
	go build -trimpath -o wiki .

test: frontend
	go test -race ./...
	npm test

check:
	go fmt ./...
	go vet ./...
