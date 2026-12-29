package main

import (
	"context"
	"log"

	"github.com/vaayne/dex/harness/ai"
)

func main() {
	if err := ai.BuildModelsDevSnapshot(context.Background(), "harness/ai/catalog/build.json.gz"); err != nil {
		log.Fatal(err)
	}
}
