package main

import (
	"context"
	"log"
	"os"

	"agenttether/internal/worker"
	"github.com/zalando/go-keyring"
)

var failAtStartup string

func main() {
	if failAtStartup == "1" {
		log.Fatal("fixture Worker startup failure")
	}
	if len(os.Args) != 4 || os.Args[1] != "run" || os.Args[2] != "-config" {
		log.Fatal("expected supervised Worker")
	}
	config := os.Args[3]
	cfg, err := worker.Load(config)
	if err != nil {
		log.Fatal(err)
	}
	keyring.MockInit()
	if err := keyring.Set("AgentTether Worker", cfg.DeviceID, os.Getenv("AGENTTETHER_FIXTURE_DEVICE_KEY")); err != nil {
		log.Fatal(err)
	}
	if err := worker.Run(context.Background(), config); err != nil {
		log.Fatal(err)
	}
}
