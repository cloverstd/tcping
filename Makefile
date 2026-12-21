NAME := tcping
BASE_BUILDDIR := build
BUILDNAME := $(GOOS)-$(GOARCH)$(if $(filter arm,$(GOARCH)),$(GOARM))
BUILDDIR := $(BASE_BUILDDIR)/$(BUILDNAME)
VERSION ?= dev
GIT_COMMIT ?= $(shell git rev-parse --short=10 HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.version=$(VERSION) -X main.gitCommit=$(GIT_COMMIT)

ifeq ($(GOOS),windows)
  ext := .exe
  archiveCmd := zip -9 -r $(NAME)-$(BUILDNAME)-$(VERSION).zip $(BUILDNAME)
else
  archiveCmd := tar czf $(NAME)-$(BUILDNAME)-$(VERSION).tar.gz $(BUILDNAME)
endif

.PHONY: default build release test integration race check clean check-env-release
default: test build

build:
	go build -ldflags "$(LDFLAGS)" .

test:
	go test -count=1 -cover ./...

integration:
	go test -count=1 -tags=integration -timeout=2m ./integration

race:
	go test -count=1 -race -coverpkg=./... -coverprofile=coverage.out ./...

check:
	@files="$$(gofmt -l *.go ping integration)"; \
	if [ -n "$$files" ]; then echo "Run gofmt on:"; echo "$$files"; exit 1; fi
	go vet -tags=integration ./...
	go mod verify

release: check-env-release
	mkdir -p $(BUILDDIR)
	cp LICENSE README.md README.zh-CN.md $(BUILDDIR)/
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags "-s -w $(LDFLAGS)" -o $(BUILDDIR)/$(NAME)$(ext) .
	cd $(BASE_BUILDDIR) && $(archiveCmd)

clean:
	go clean
	rm -rf $(BASE_BUILDDIR)

check-env-release:
	@test -n "$(GOOS)" || (echo "Environment variable GOOS not set"; exit 1)
	@test -n "$(GOARCH)" || (echo "Environment variable GOARCH not set"; exit 1)
