GO ?= go

.PHONY: build test run-demo

build:
	$(GO) build -o ./bin/hotreload ./cmd/hotreload

test:
	$(GO) test ./...

run-demo: build
	./bin/hotreload --root ./testserver --build "go build -o ./bin/testserver ./testserver/cmd/server" --exec "./bin/testserver"

