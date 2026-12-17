VERSION ?= 0.1.0
PLATFORM := $(shell go env GOOS)_$(shell go env GOARCH)
MIRROR ?= $(HOME)/.terraform.d/plugins
PROVIDER_DIR := $(MIRROR)/registry.terraform.io/rodriguezst/colab/$(VERSION)/$(PLATFORM)

.PHONY: build auth install test
build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/terraform-provider-colab .

auth:
	go build -o bin/colab-auth ./cmd/colab-auth

install: build
	install -Dm755 bin/terraform-provider-colab $(PROVIDER_DIR)/terraform-provider-colab_v$(VERSION)

test:
	go test ./...
	go vet ./...
	terraform fmt -check -recursive examples
