package main

import (
	"log"

	"github.com/vaayne/dex/internal/runner/sshenv"
)

func main() {
	if err := sshenv.RunMain(); err != nil {
		log.Fatal(err)
	}
}
