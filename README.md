# ami — Official Amdoso CLI

> **From Code Facts to Living Assets.**  
> Zero-annotation AST API contract scanner & uploader for [Amdoso](https://amdoso.com).

## Install

### One-line Script (macOS / Linux)
```bash
curl -fsSL https://amdoso.com/install.sh | sh
```

### Homebrew (macOS / Linux)
```bash
brew install amdoso/tap/ami
```

### Go Toolchain (Go 1.22+)
```bash
go install github.com/amdoso/ami/cmd/ami@latest
```

## Quick Start

```bash
# 1. Initialize .amdoso.yaml in your backend repository
ami init

# 2. Preview contract diff against target release
ami diff --release v1.0.0

# 3. Push verified AST code facts to Amdoso
export AMDOSO_TOKEN=ami_ci_...
ami push --release v1.0.0

# 4. Optional: auto-push on every git push
ami hook install
```

## Supported Frameworks
- **Go (Native AST)**: Gin, Chi, Echo, go-zero
- **Multi-Language Plugins**: External subprocess plugins (`ami-plugin-<lang>`) via Amdoso Ingestion Protocol v2

## Documentation
- CLI Guide: https://amdoso.com/docs/cli
- MCP & AI Coding Agents: https://amdoso.com/docs/mcp
