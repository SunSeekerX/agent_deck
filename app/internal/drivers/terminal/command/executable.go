package shellcmd

import (
	"fmt"
	"os"
	"path/filepath"
)

// RunnerExecutable resolves the console worker shipped beside the GUI. A GUI
// PE executable cannot reliably participate in terminal input/output pipelines.
func RunnerExecutable(application, workingDirectory string, development bool) (string, error) {
	candidates := []string{filepath.Join(filepath.Dir(application), "lib", "command_runner.exe")}
	if development && workingDirectory != "" {
		candidates = append(candidates, filepath.Join(workingDirectory, "lib", "command_runner.exe"), filepath.Join(workingDirectory, "app", "lib", "command_runner.exe"))
	}
	for _, path := range candidates {
		if st, err := os.Stat(path); err == nil && !st.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("command runner is unavailable; rebuild AgentDeck with app/scripts/build.ps1")
}
