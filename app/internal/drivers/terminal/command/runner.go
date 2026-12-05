package shellcmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
)

// HandleInternal runs before desktop initialization and never opens user data
// stores. Arguments supplied by the shell contain markers, not parameter values.
func HandleInternal(args []string) (bool, int) {
	if len(args) == 0 || (args[0] != "--internal-command-run" && args[0] != "--internal-command-argv" && args[0] != "--internal-command-native") {
		return false, 0
	}
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "missing command input")
		return true, 2
	}
	// The foreground application owns Ctrl+C. Console events also reach this
	// waiting worker, which must not exit while the application keeps running.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	var err error
	if args[0] == "--internal-command-native" {
		var argv []string
		argv, err = readNativeInput(args[1])
		if err == nil {
			err = runNative(argv)
		}
	} else {
		var p payload
		p, err = readPayload(args[1])
		if err == nil {
			if args[0] == "--internal-command-run" {
				err = runScript(p, args[1])
			} else {
				argv := args[2:]
				if len(argv) > 0 && argv[0] == "--" {
					argv = argv[1:]
				}
				bound := make([]string, len(argv))
				for i, arg := range argv {
					bound[i] = replaceBindings(arg, p.Bindings)
				}
				err = runBound(argv, bound, p, args[1])
			}
		}
	}
	if err == nil {
		return true, 0
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return true, exit.ExitCode()
	}
	fmt.Fprintln(os.Stderr, err)
	return true, 1
}

func readPayload(path string) (payload, error) {
	var p payload
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&p)
	if err == nil && (p.Shell.Program == "" || len(p.Bindings) == 0 || p.Prefix == "") {
		err = fmt.Errorf("invalid command input")
	}
	return p, err
}

func readNativeInput(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var argv []string
	err = json.Unmarshal(data, &argv)
	return argv, err
}

func replaceBindings(s string, values map[string]string) string {
	// A single replacement pass prevents an inserted value being interpreted as
	// another parameter, even when that value resembles a marker.
	pairs := make([]string, 0, len(values)*2)
	for key, value := range values {
		pairs = append(pairs, key, value)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

func attach(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
