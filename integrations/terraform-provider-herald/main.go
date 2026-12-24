package main

import (
	"context"
	"log"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

func main() {
	err := providerserver.Serve(context.Background(), provider.New, providerserver.ServeOpts{
		Address: "registry.terraform.io/dvorinka/herald",
	})
	if err != nil {
		log.Fatal(err)
	}
}
