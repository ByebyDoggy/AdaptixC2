.PHONY: build test
build:
	mkdir -p dist
	GOWORK=off CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/torrelay .
test:
	GOWORK=off go test ./...
