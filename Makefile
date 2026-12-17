VERSION ?= 0.1.0
PLATFORM := $(shell go env GOOS)_$(shell go env GOARCH)
MIRROR ?= $(HOME)/.terraform.d/plugins
PROVIDER_DIR := $(MIRROR)/registry.terraform.io/rodriguezst/google-colab/$(VERSION)/$(PLATFORM)

.PHONY: build auth install package test
build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/terraform-provider-google-colab .

auth:
	go build -o bin/colab-auth ./cmd/colab-auth

install: build
	install -Dm755 bin/terraform-provider-google-colab $(PROVIDER_DIR)/terraform-provider-google-colab_v$(VERSION)

package: build auth
	mkdir -p dist
	install -m755 bin/terraform-provider-google-colab bin/terraform-provider-google-colab_v$(VERSION)
	zip -qj - bin/terraform-provider-google-colab_v$(VERSION) > dist/terraform-provider-google-colab_$(VERSION)_$(PLATFORM).zip
	tar -czf dist/colab-auth_$(VERSION)_$(PLATFORM).tar.gz -C bin colab-auth

test:
	go test ./...
	go vet ./...
	terraform fmt -check -recursive examples
