BINARY_NAME=claude-dashboard
VERSION?=$(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS=-ldflags "-s -w -X main.version=$(VERSION)"

# The Go compiler can put two variables that are both in use in the same memory, which
# gives wrong results without an error: https://github.com/golang/go/issues/84367
# This turns that step off. It is in .goreleaser.yml too. Both can go, together with
# .github/mergelocals, when the Go version in go.mod has the fix: then
# "go run ./.github/mergelocals" prints nothing.
export GOFLAGS += -gcflags=all=-d=mergelocals=0

.PHONY: build install clean test vet run fmt lint tidy demo

build:
	go build $(LDFLAGS) -o bin/$(BINARY_NAME) ./cmd/claude-dashboard

install:
	go install $(LDFLAGS) ./cmd/claude-dashboard

clean:
	rm -rf bin/

test:
	go test ./...

vet:
	go vet ./...

run: build
	./bin/$(BINARY_NAME)

fmt:
	go fmt ./...

lint:
	golangci-lint run

tidy:
	go mod tidy

demo: build
	vhs demo/demo.tape
	vhs demo/handoff.tape
