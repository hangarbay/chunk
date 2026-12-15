.PHONY: run test integTest validate vet release publish snapshot site site-build

run:
	go run ./cmd/chunk

test:
	go test ./...

integTest:
	go test -tags=integration ./...

validate:
	ascii validate ascii

vet:
	go vet ./...

release:
	go test ./...
	go build -o dist/chunk ./cmd/chunk

publish: release
	@set -eu; \
	[ -z "$$(git status --porcelain)" ] || { echo "working tree must be clean" >&2; exit 1; }; \
	latest=$$(git tag --list 'v[0-9]*' --sort=-version:refname | head -n 1); \
	[ -n "$$latest" ] || { echo "no existing version tag found" >&2; exit 1; }; \
	version=$${latest#v}; \
	major=$${version%%.*}; rest=$${version#*.}; minor=$${rest%%.*}; patch=$${rest#*.}; \
	case "$$major.$$minor.$$patch" in *[!0-9.]*) echo "latest tag is not semantic versioning: $$latest" >&2; exit 1 ;; esac; \
	tag="v$$major.$$((minor + 1)).0"; \
	git tag "$$tag"; \
	git push origin "$$tag"; \
	echo "Published tag $$tag; GoReleaser builds the release from it"

snapshot:
	goreleaser release --snapshot --clean

site-build:
	rm -rf _site
	mkdir -p _site
	cp -R site/. _site/
	cp assets/chunk.svg assets/demo.gif _site/assets/

site: site-build
	python3 -m http.server 8080 --directory _site
