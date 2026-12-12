.PHONY: run test integTest release

run:
	go run ./cmd/chunk

test:
	go test ./...

integTest:
	go test -tags=integration ./...

release:
	go test ./...
	go build -o dist/chunk ./cmd/chunk
