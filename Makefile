.PHONY: run test integTest validate release snapshot

run:
	go run ./cmd/chunk

test:
	go test ./...

integTest:
	go test -tags=integration ./...

validate:
	ascii validate ascii

release:
	go test ./...
	go build -o dist/chunk ./cmd/chunk

snapshot:
	goreleaser release --snapshot --clean
