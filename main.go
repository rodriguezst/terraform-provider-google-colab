package main

import (
	"context"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/rodriguezst/terraform-provider-google-colab/internal/provider"
)

var version = "dev"

func main() {
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/rodriguezst/google-colab",
	})
	if err != nil {
		log.Fatal(err)
	}
}
