package main

import (
	"fmt"
	"os"

	shellcmd "agent_deck/internal/drivers/terminal/command"
)

func main() {
	if handled, code := shellcmd.HandleInternal(os.Args[1:]); handled {
		os.Exit(code)
	}
	fmt.Fprintln(os.Stderr, "AgentDeck command runner: missing internal command request")
	os.Exit(2)
}
