package main

import (
	"log/slog"
	"os"

	"github.com/Meduzz/PocketGW/cmd"
	"github.com/Meduzz/commando"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	cmd.Setup()

	if err := commando.Execute("pocketgw"); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}
