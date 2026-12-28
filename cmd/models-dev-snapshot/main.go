package main

import (
	"context"
	"log"

	"github.com/vaayne/dex/internal/engine"
)

func main() {
	if err := engine.BuildModelsDevSnapshot(context.Background(), "internal/engine/catalog/build.json.gz"); err != nil {
		log.Fatal(err)
	}
}
