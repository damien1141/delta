# Delta — build/run helpers.
#
#   make          build everything (frontend + server binary)
#   make run      build, then run the server (serves web/dist on :9003)
#   make dev      frontend dev server (vite, proxies /api to :9003 —
#                 run `make dev-server` in another terminal)
#   make test     vet + typecheck + build (the full gate)
#   make clean    remove build artifacts

BIN     := bin/delta
WEB     := web
SERVER  := server
STATIC  := $(WEB)/dist

.PHONY: all build web server run dev dev-server test vet tidy clean

all: build

## build: frontend + server binary
build: web server

## web: install deps and build the SPA into web/dist
web:
	cd $(WEB) && bun install && bun run build

## server: compile the Go backend to bin/delta
server:
	cd $(SERVER) && go build -o ../$(BIN) .

## run: build, then serve on the configured port (default :9003)
run: build
	./$(BIN) -static $(STATIC)

## dev: vite dev server with HMR (needs `make dev-server` for the API)
dev:
	cd $(WEB) && bun run dev

## dev-server: backend for development, rescanning the library on start
dev-server: server
	./$(BIN) -static $(STATIC) -scan

## test: go vet + typescript check + full build
test: vet
	cd $(SERVER) && go vet ./...
	cd $(WEB) && bunx tsc --noEmit
	$(MAKE) build

## vet: fast compile check of the Go side
vet:
	cd $(SERVER) && go build ./...

## tidy: go mod tidy
tidy:
	cd $(SERVER) && go mod tidy

## clean: remove binaries and build output
clean:
	rm -rf $(BIN) $(STATIC)