package cmd

import (
	"github.com/Meduzz/commando"
	"github.com/Meduzz/commando/builder"
	"github.com/Meduzz/commando/flags"
	"github.com/Meduzz/commando/registry"
)

func Setup() {
	registry.RegisterCommand(commando.CommandBuilder("start", func(cb builder.CommandBuilder) {
		cb.Description("start the gateway")
		cb.Flag(flags.StringFlag("config", "config.yaml", "path to config"))
		cb.Handler(start)
	}))
}
