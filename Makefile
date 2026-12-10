BINARY  := meshirc
PKG     := ./cmd/meshirc
DIST    := dist
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS := -trimpath
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

export CGO_ENABLED ?= 0

.PHONY: all build run test race vet check install release clean help

all: build

build: ## Собрать бинарник для текущей платформы
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

run: build ## Собрать и запустить (аргументы: make run ARGS="--nick greg")
	./$(BINARY) $(ARGS)

test: ## Тесты
	go test ./...

race: ## Тесты с race-детектором (как в CI)
	CGO_ENABLED=1 go test -race ./...

vet: ## go vet
	go vet ./...

check: vet race ## vet + race-тесты (как в CI)

install: ## go install с версией
	go install $(GOFLAGS) -ldflags "$(LDFLAGS)" $(PKG)

release: ## Кросс-сборка всех платформ в dist/
	@mkdir -p $(DIST)
	@for t in $(PLATFORMS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
		echo "→ $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch go build $(GOFLAGS) -ldflags "$(LDFLAGS)" \
			-o $(DIST)/$(BINARY)-$$os-$$arch$$ext $(PKG) || exit 1; \
	done

clean: ## Удалить артефакты сборки
	rm -rf $(BINARY) $(DIST)

help: ## Список целей
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'
