//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "diskscan_wsl must be compiled with GOOS=linux")
	os.Exit(1)
}
