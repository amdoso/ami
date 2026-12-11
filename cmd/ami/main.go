package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/amdoso/ami/internal/config"
	"github.com/amdoso/ami/internal/plugin"
	"github.com/amdoso/ami/pkg/astgo"
	"github.com/amdoso/ami/pkg/protocol"
)

const cliVersion = "2.1.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	sub := os.Args[1]
	args := os.Args[2:]

	switch sub {
	case "init":
		cmdInit(args)
	case "hook":
		cmdHook(args)
	case "scan":
		cmdScan(args)
	case "diff":
		cmdIngest(args, true)
	case "push":
		cmdIngest(args, false)
	case "status":
		cmdStatus(args)
	case "mcp":
		cmdMCP(args)
	case "-h", "--help", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", sub)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`Amdoso CLI (ami) — From Code Facts to Living Assets (https://amdoso.com)

Usage:
  ami init   [--dir .] [--project future] [--service my-svc]       Auto-detect language & generate .amdoso.yaml
  ami hook   install|uninstall [--dir .]                           Install/remove Git pre-push incremental hook
  ami scan   [--dir .] [--diff]                                    Scan AST (Go native or ami-plugin-<lang>)
  ami diff   [--dir .] [--diff] [--release v2.3.0] [--task REQ-1]  Preview changes against Amdoso server
  ami push   [--dir .] [--diff] [--release v2.3.0] [--task REQ-1]  Push code-fact APIs to Amdoso server
  ami status [--hub http://127.0.0.1:38113]                         Show service health matrix in terminal
  ami mcp    [--hub http://127.0.0.1:38113]                         Print MCP server config for AI IDEs`)
}

func cmdInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", ".", "target service directory")
	hub := fs.String("hub", "http://127.0.0.1:38113", "Amdoso server URL")
	proj := fs.String("project", "future", "project code")
	srv := fs.String("service", "", "service key (defaults to directory name)")
	_ = fs.Parse(args)

	absDir, _ := filepath.Abs(*dir)
	serviceKey := *srv
	if serviceKey == "" {
		serviceKey = filepath.Base(absDir)
	}

	lang, fw := detectLanguage(absDir)
	content := fmt.Sprintf(`hubUrl: "%s"
projectCode: "%s"
serviceKey: "%s"
serviceName: "%s"
language: "%s"
framework: "%s"
envKey: "dev"
baseUrl: "http://127.0.0.1:38113"
gitBaseBranch: "origin/main"
`, *hub, *proj, serviceKey, serviceKey, lang, fw)

	outPath := filepath.Join(absDir, ".amdoso.yaml")
	if err := os.WriteFile(outPath, []byte(content), 0644); err != nil {
		fatalf("write %s failed: %v", outPath, err)
	}
	fmt.Printf("[ami] initialized %s (detected language=%s, framework=%s)\n", outPath, lang, fw)
}

func detectLanguage(dir string) (string, string) {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return "go", "gin"
	}
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err == nil {
		return "ts", "express"
	}
	if _, err := os.Stat(filepath.Join(dir, "pom.xml")); err == nil {
		return "java", "spring"
	}
	if _, err := os.Stat(filepath.Join(dir, "pyproject.toml")); err == nil {
		return "python", "fastapi"
	}
	return "go", "gin"
}

func cmdHook(args []string) {
	if len(args) < 1 {
		fatalf("usage: ami hook install|uninstall [--dir .] [--preview]")
	}
	action := args[0]
	fs := flag.NewFlagSet("hook", flag.ExitOnError)
	dir := fs.String("dir", ".", "git repository directory")
	previewOnly := fs.Bool("preview", false, "only preview diff instead of pushing contracts")
	_ = fs.Parse(args[1:])

	absDir, _ := filepath.Abs(*dir)
	gitTop := gitOutput(absDir, "rev-parse", "--show-toplevel")
	if gitTop == "" {
		fatalf("not a git repository: %s", absDir)
	}
	hookPath := filepath.Join(gitTop, ".git", "hooks", "pre-push")

	switch action {
	case "install":
		cmdLine := `ami push --release "$BRANCH" || true`
		modeDesc := "auto-push by current Git branch"
		if *previewOnly {
			cmdLine = `ami diff --diff --release "$BRANCH" || true`
			modeDesc = "preview-only diff"
		}
		script := fmt.Sprintf(`#!/bin/sh
# Amdoso pre-push AST sync hook (%s)
if [ "$AMDOSO_SKIP" = "1" ]; then
  echo "[ami] AMDOSO_SKIP=1 set, skipping AST sync."
  exit 0
fi
if command -v ami >/dev/null 2>&1; then
  BRANCH="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo dev)"
  echo "[ami] Syncing AST code facts for branch '$BRANCH'..."
  %s
fi
exit 0
`, modeDesc, cmdLine)
		if err := os.WriteFile(hookPath, []byte(script), 0755); err != nil {
			fatalf("write hook failed: %v", err)
		}
		fmt.Printf("[ami] installed Git pre-push hook (%s) at %s (bypass with AMDOSO_SKIP=1 git push)\n", modeDesc, hookPath)
	case "uninstall":
		if err := os.Remove(hookPath); err != nil && !os.IsNotExist(err) {
			fatalf("remove hook failed: %v", err)
		}
		fmt.Printf("[ami] removed Git pre-push hook at %s\n", hookPath)
	default:
		fatalf("unknown hook action: %s (expected install or uninstall)", action)
	}
}

func runScanner(absDir string, cfg *config.ProjectConfig, changed map[string]bool) ([]protocol.EndpointSpec, string, string, error) {
	lang := "go"
	fw := "gin"
	if cfg != nil {
		if cfg.Language != "" {
			lang = strings.ToLower(cfg.Language)
		}
		if cfg.Framework != "" {
			fw = cfg.Framework
		}
	}
	if lang == "go" {
		eps, err := astgo.ScanDir(absDir, changed)
		return eps, "ami-scanner-go", cliVersion, err
	}
	// Normalize typescript -> ts for plugin binary name
	pluginLang := lang
	if pluginLang == "typescript" {
		pluginLang = "ts"
	}
	out, err := plugin.RunExternalScanner(pluginLang, fw, absDir, changed)
	if err != nil {
		return nil, "", "", err
	}
	return out.Endpoints, out.ScannerName, out.ScannerVersion, nil
}

func cmdScan(args []string) {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	dir := fs.String("dir", ".", "target service directory")
	diffOnly := fs.Bool("diff", false, "only scan git changed files")
	_ = fs.Parse(args)

	absDir, _ := filepath.Abs(*dir)
	changed := map[string]bool{}
	if *diffOnly {
		changed = gitChangedFiles(absDir)
	}

	cfg, _ := config.Load(filepath.Join(absDir, ".amdoso.yaml"))
	eps, sName, sVer, err := runScanner(absDir, cfg, changed)
	if err != nil {
		fatalf("scan failed: %v", err)
	}
	b, _ := json.MarshalIndent(eps, "", "  ")
	fmt.Println(string(b))
	fmt.Fprintf(os.Stderr, "\n[ami] scanned %d endpoint(s) via %s@%s from %s\n", len(eps), sName, sVer, absDir)
}

func cmdIngest(args []string, preview bool) {
	name := "push"
	if preview {
		name = "diff"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	dir := fs.String("dir", ".", "target service directory")
	cfgPath := fs.String("config", "", "path to .amdoso.yaml")
	diffOnly := fs.Bool("diff", false, "git diff incremental mode")
	release := fs.String("release", "", "target release version (e.g. v2.3.0)")
	taskKey := fs.String("task", "", "target task/requirement key (e.g. REQ-1024)")
	token := fs.String("token", os.Getenv("AMDOSO_TOKEN"), "Amdoso CI/User token (or env AMDOSO_TOKEN)")
	_ = fs.Parse(args)

	absDir, _ := filepath.Abs(*dir)
	cPath := *cfgPath
	if cPath == "" {
		cPath = filepath.Join(absDir, ".amdoso.yaml")
	}
	cfg, err := config.Load(cPath)
	if err != nil {
		fatalf("%v", err)
	}
	if *token == "" {
		*token = "ami_ci_dev_local_amdoso_2026"
	}

	changed := map[string]bool{}
	mode := "FULL"
	if *diffOnly {
		changed = gitChangedFiles(absDir)
		mode = "DIFF"
	}

	eps, scannerName, scannerVer, err := runScanner(absDir, cfg, changed)
	if err != nil {
		fatalf("AST scan failed: %v", err)
	}

	resolvedTask := *taskKey
	if resolvedTask == "" {
		for _, ep := range eps {
			if v, ok := ep.Extensions["x-requirement"].(string); ok && v != "" {
				resolvedTask = v
				break
			}
		}
	}

	commit := gitOutput(absDir, "rev-parse", "--short", "HEAD")
	branch := gitOutput(absDir, "rev-parse", "--abbrev-ref", "HEAD")

	payload := protocol.IngestPayload{
		ProtocolVersion: protocol.ProtocolVersion,
		Mode:            mode,
		ProjectCode:     cfg.ProjectCode,
		Service: protocol.ServiceInfo{
			ServiceKey: cfg.ServiceKey,
			Name:       cfg.ServiceName,
			Language:   cfg.Language,
			Framework:  cfg.Framework,
			RepoURL:    cfg.RepoURL,
			Scanner: protocol.ScannerInfo{
				Name:    scannerName,
				Version: scannerVer,
			},
		},
		Target: protocol.TargetInfo{
			ReleaseVersion: *release,
			TaskKey:        resolvedTask,
			EnvKey:         cfg.EnvKey,
			BaseURL:        cfg.BaseURL,
		},
		Git: protocol.GitInfo{
			Branch: branch,
			Commit: commit,
		},
		Endpoints: eps,
	}

	endpoint := "/api/v2/ingest/push"
	if preview {
		endpoint = "/api/v2/ingest/preview"
	}
	url := strings.TrimRight(cfg.HubURL, "/") + endpoint

	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+*token)
	req.Header.Set("X-Amdoso-Protocol", protocol.ProtocolVersion)
	idemp := sha256.Sum256([]byte(cfg.ServiceKey + ":" + *release + ":" + commit + ":" + mode))
	req.Header.Set("X-Idempotency-Key", hex.EncodeToString(idemp[:16]))

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fatalf("request %s failed: %v", url, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	var apiResp struct {
		Code    int                     `json:"code"`
		ErrCode string                  `json:"errCode"`
		Message string                  `json:"message"`
		Data    protocol.IngestResponse `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &apiResp); err != nil {
		fatalf("invalid response (%d): %s", resp.StatusCode, string(respBytes))
	}
	if resp.StatusCode >= 400 || apiResp.Code != 0 {
		fatalf("[%s] %s", apiResp.ErrCode, apiResp.Message)
	}

	d := apiResp.Data
	modeLabel := "PUSHED"
	if preview {
		modeLabel = "PREVIEW"
	}
	fmt.Printf("\n[%s] Amdoso %s | Scanner: %s@%s | Project: %s | Service: %s | Release: %s | Task: %s\n",
		modeLabel, protocol.ProtocolVersion, scannerName, scannerVer, cfg.ProjectCode, cfg.ServiceKey, d.ReleaseVersion, d.TaskKey)
	fmt.Printf("Summary: +%d created, ~%d updated, -%d deleted, =%d unchanged\n\n",
		d.Summary.Created, d.Summary.Updated, d.Summary.Deleted, d.Summary.Unchanged)
	fmt.Printf("%-10s %-8s %-34s %s\n", "CHANGE", "METHOD", "PATH", "PORTAL URL")
	fmt.Println(strings.Repeat("-", 96))
	for _, ch := range d.Changes {
		fmt.Printf("%-10s %-8s %-34s %s\n", ch.ChangeType, ch.Method, ch.Path, ch.PortalURL)
	}
}

func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	hub := fs.String("hub", "http://127.0.0.1:38113", "Amdoso server URL")
	_ = fs.Parse(args)

	resp, err := http.Get(strings.TrimRight(*hub, "/") + "/api/v2/ops/health-matrix")
	if err != nil {
		fatalf("status request failed: %v", err)
	}
	defer resp.Body.Close()

	var out struct {
		Data struct {
			Items []struct {
				ProjectCode   string `json:"projectCode"`
				ServiceKey    string `json:"serviceKey"`
				EnvKey        string `json:"envKey"`
				HealthStatus  string `json:"healthStatus"`
				LastLatencyMs int    `json:"lastLatencyMs"`
				BaseURL       string `json:"baseUrl"`
			} `json:"items"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	fmt.Printf("%-10s %-20s %-10s %-8s %-10s %s\n", "PROJECT", "SERVICE", "ENV", "STATUS", "LATENCY", "URL")
	fmt.Println(strings.Repeat("-", 88))
	for _, it := range out.Data.Items {
		fmt.Printf("%-10s %-20s %-10s %-8s %-10s %s\n",
			it.ProjectCode, it.ServiceKey, it.EnvKey, it.HealthStatus, fmt.Sprintf("%dms", it.LastLatencyMs), it.BaseURL)
	}
}

func cmdMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	hub := fs.String("hub", "http://127.0.0.1:38113", "Amdoso server URL")
	_ = fs.Parse(args)

	cfg := map[string]any{
		"mcpServers": map[string]any{
			"amdoso": map[string]any{
				"url": strings.TrimRight(*hub, "/") + "/mcp",
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	fmt.Println("# Add to Antigravity / Cursor / Claude Code mcp_config.json:")
	fmt.Println(string(b))
}

func gitChangedFiles(dir string) map[string]bool {
	out := gitOutput(dir, "diff", "--name-only", "HEAD")
	res := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.TrimSpace(line); f != "" {
			res[filepath.ToSlash(f)] = true
		}
	}
	return res
}

func gitOutput(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[ami error] "+format+"\n", args...)
	os.Exit(1)
}
