.PHONY: run test integTest release

run:
	go run .

test:
	go test ./...

integTest:
	go test -tags=integration ./...

release:
	go test ./...
	go build -o dist/chunk .
