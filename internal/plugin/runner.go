package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/amdoso/ami/pkg/protocol"
)

// PluginInput is sent over stdin to `ami-plugin-<lang>`.
type PluginInput struct {
	Dir          string   `json:"dir"`
	Language     string   `json:"language"`
	Framework    string   `json:"framework"`
	ChangedFiles []string `json:"changedFiles,omitempty"`
}

// PluginOutput is read from stdout of `ami-plugin-<lang>`.
type PluginOutput struct {
	ScannerName    string                  `json:"scannerName"`
	ScannerVersion string                  `json:"scannerVersion"`
	Endpoints      []protocol.EndpointSpec `json:"endpoints"`
}

// RunExternalScanner locates and executes `ami-plugin-<lang>` via stdin/stdout JSON protocol.
func RunExternalScanner(lang, framework, dir string, changed map[string]bool) (*PluginOutput, error) {
	binName := "ami-plugin-" + lang
	binPath, err := resolvePluginBinary(binName, dir)
	if err != nil {
		return nil, err
	}

	changedList := make([]string, 0, len(changed))
	for f := range changed {
		changedList = append(changedList, f)
	}
	inputBytes, _ := json.Marshal(PluginInput{
		Dir:          dir,
		Language:     lang,
		Framework:    framework,
		ChangedFiles: changedList,
	})

	cmd := exec.Command(binPath)
	cmd.Stdin = bytes.NewReader(inputBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("plugin %s failed: %v (%s)", binName, err, stderr.String())
	}

	var out PluginOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("invalid JSON output from %s: %w (raw: %s)", binName, err, stdout.String())
	}
	return &out, nil
}

func resolvePluginBinary(binName, projectDir string) (string, error) {
	// 1. Check PATH
	if p, err := exec.LookPath(binName); err == nil {
		return p, nil
	}
	// 2. Check next to current ami executable, ~/.amdoso/plugins/, and repo plugins/
	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(exeDir, binName),
		filepath.Join(exeDir, "..", "plugins", binName, binName),
		filepath.Join(home, ".amdoso", "plugins", binName),
		filepath.Join(projectDir, "plugins", binName, binName),
		filepath.Join(projectDir, "..", "..", "plugins", binName, binName),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("external AST plugin %q not found in PATH or ~/.amdoso/plugins/ (install it to scan %s projects)", binName, binName)
}
