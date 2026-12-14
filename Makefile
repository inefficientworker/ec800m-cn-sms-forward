.PHONY: all build web-install web-build web-typecheck web-test backend-build backend-test test run clean help

WEB_DIR := smsback/web
BACK_DIR := smsback
BIN := $(BACK_DIR)/smsback
CONFIG ?= config.json

all: build

help:
	@echo "Available targets:"
	@echo "  make build          Build frontend assets and compile Go single binary (smsback/smsback)"
	@echo "  make web-install    Install frontend dependencies with pnpm"
	@echo "  make web-build      Build embedded frontend assets into smsback/web/dist"
	@echo "  make backend-build  Compile Go binary (requires frontend dist built)"
	@echo "  make test           Run frontend typecheck/tests and Go vet/race tests"
	@echo "  make run            Build and start smsback (override config with CONFIG=path)"
	@echo "  make clean          Remove compiled Go binary"

$(WEB_DIR)/node_modules: $(WEB_DIR)/package.json $(WEB_DIR)/pnpm-lock.yaml
	cd $(WEB_DIR) && pnpm install

web-install:
	cd $(WEB_DIR) && pnpm install

web-typecheck: $(WEB_DIR)/node_modules
	cd $(WEB_DIR) && pnpm run typecheck

web-test: $(WEB_DIR)/node_modules
	cd $(WEB_DIR) && pnpm test

web-build: $(WEB_DIR)/node_modules
	cd $(WEB_DIR) && pnpm run build

backend-build:
	cd $(BACK_DIR) && go build -v -trimpath -ldflags='-s -w -buildid=' -o smsback .

backend-test:
	cd $(BACK_DIR) && go vet ./... && go test -v -race ./...

build: web-build backend-build

test: web-typecheck web-test backend-test

run: build
	cd $(BACK_DIR) && ./smsback -c $(CONFIG)

clean:
	rm -f $(BIN)
