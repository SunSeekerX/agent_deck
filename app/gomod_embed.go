package main

import (
	_ "embed"

	"agent_deck/internal/core/buildinfo"
)

//go:embed go.mod
var embeddedGoMod string

func init() {
	buildinfo.RegisterGoMod(embeddedGoMod)
}
