#!/usr/bin/env bash
# Interactive setup script for delegate-mcp.
# Installs the binary, writes <bin-dir>/config.json (0600), installs skills into
# ~/.local/share/delegate-mcp/skills, and links/registers selected coding agents
# with zero env vars or model names exposed in agent configs.
set -euo pipefail

REPO_SLUG="${DELEGATE_GITHUB_REPO:-ellenox/delegate-mcp}"
VERSION="${DELEGATE_VERSION:-latest}"
BIN_DIR="${DELEGATE_BIN_DIR:-$HOME/.local/bin}"
SKILLS_HOME="${DELEGATE_SKILLS_HOME:-$HOME/.local/share/delegate-mcp/skills}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
MANUAL_ONLY=0
AUTO_YES=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --manual) MANUAL_ONLY=1; shift ;;
    -y|--yes) AUTO_YES=1; shift ;;
    --repo) REPO_SLUG="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --bin-dir) BIN_DIR="$2"; shift 2 ;;
    -h|--help)
      cat <<'EOF'
Usage: scripts/setup.sh [options]
  --manual           Print manual config snippets without modifying any agent configs
  -y, --yes          Skip the initial confirmation prompt
  --repo OWNER/REPO  GitHub repo for prebuilt release downloads
  --version TAG      Release tag to download (default: latest)
  --bin-dir DIR      Where to install delegate-mcp and config.json (default: ~/.local/bin)
EOF
      exit 0
      ;;
    *) echo "Unknown option: $1" >&2; exit 1 ;;
  esac
done

detect_platform() {
  local os arch
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  arch="$(uname -m)"
  case "$os" in
    linux|darwin) ;;
    *) echo "Unsupported OS for bash installer: $os (download the Windows .exe from GitHub Releases)" >&2; exit 1 ;;
  esac
  case "$arch" in
    x86_64|amd64) arch="amd64" ;;
    arm64|aarch64) arch="arm64" ;;
    *) echo "Unsupported architecture: $arch" >&2; exit 1 ;;
  esac
  echo "${os}-${arch}"
}

install_binary() {
  mkdir -p "$BIN_DIR"
  local target="$BIN_DIR/delegate-mcp"
  if [[ -x "$REPO_ROOT/delegate-mcp" ]]; then
    echo "Using local binary: $REPO_ROOT/delegate-mcp" >&2
    cp "$REPO_ROOT/delegate-mcp" "$target"
    chmod +x "$target"
    echo "$target"
    return
  fi

  local plat asset url
  plat="$(detect_platform)"
  asset="delegate-mcp-${plat}"
  if [[ "$VERSION" == "latest" ]]; then
    url="https://github.com/${REPO_SLUG}/releases/latest/download/${asset}"
  else
    url="https://github.com/${REPO_SLUG}/releases/download/${VERSION}/${asset}"
  fi

  echo "Downloading prebuilt binary from: $url" >&2
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$target"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$target" "$url"
  else
    echo "Neither curl nor wget found. Build locally with: CGO_ENABLED=0 go build -o delegate-mcp ." >&2
    exit 1
  fi
  chmod +x "$target"
  echo "$target"
}

install_canonical_skills() {
  mkdir -p "$SKILLS_HOME"
  if [[ -d "$REPO_ROOT/skills" ]]; then
    for d in "$REPO_ROOT"/skills/delegate-*; do
      [[ -d "$d" ]] || continue
      local name
      name="$(basename "$d")"
      rm -rf "$SKILLS_HOME/$name"
      cp -R "$d" "$SKILLS_HOME/$name"
    done
    echo "Copied skills into $SKILLS_HOME"
    return
  fi

  local url tmp_tar
  if [[ "$VERSION" == "latest" ]]; then
    url="https://github.com/${REPO_SLUG}/releases/latest/download/delegate-mcp-skills.tar.gz"
  else
    url="https://github.com/${REPO_SLUG}/releases/download/${VERSION}/delegate-mcp-skills.tar.gz"
  fi
  tmp_tar="$(mktemp)"
  echo "Downloading skills bundle from: $url"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$tmp_tar"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$tmp_tar" "$url"
  else
    rm -f "$tmp_tar"
    echo "Neither curl nor wget found; cannot download skills bundle." >&2
    return 1
  fi
  tar -xzf "$tmp_tar" --strip-components=1 -C "$SKILLS_HOME"
  rm -f "$tmp_tar"
  echo "Extracted skills into $SKILLS_HOME"
}

write_config_json() {
  local cfg_path="$BIN_DIR/config.json"
  local chat_url="$1" model="$2"
  umask 077
  cat > "$cfg_path" <<EOF
{
  "endpoint": "$chat_url",
  "model": "$model",
  "timeout_seconds": 300,
  "max_concurrency": 3,
  "cooldown_seconds": 60,
  "dashboard": {
    "host": "127.0.0.1",
    "port": 8787
  }
}
EOF
  chmod 600 "$cfg_path"
  echo "Wrote local config: $cfg_path (edit anytime; hot-reloaded on next call)"
}

install_skills_to() {
  local dest="$1"
  mkdir -p "$dest"
  for d in "$SKILLS_HOME"/delegate-*; do
    [[ -d "$d" ]] || continue
    local name
    name="$(basename "$d")"
    ln -sfn "$d" "$dest/$name"
  done
  echo "  + Symlinked delegate-* skills into $dest -> $SKILLS_HOME"
}

print_manual_snippets() {
  local bin="$1"
  cat <<EOF

=== Manual Configuration (zero env vars needed — reads $BIN_DIR/config.json) ===

1. Claude Code (CLI):
   claude mcp add --scope user delegate-helper -- "$bin"
   Skills dir: ~/.claude/skills/

2. Antigravity (~/.gemini/config/mcp_config.json):
   {
     "mcpServers": {
       "delegate-helper": {
         "command": "$bin",
         "args": [],
         "disabled": false
       }
     }
   }
   Skills dir: ~/.gemini/config/skills/

3. Codex (~/.codex/config.toml):
   [mcp_servers.delegate-helper]
   tool_timeout_sec = 315
   command = "$bin"
   args = []
   Skills dir: ~/.codex/skills/

4. OpenCode (~/.config/opencode/opencode.json):
   "delegate-helper": {
     "type": "local",
     "command": ["$bin"]
   }
   Skills dir: ~/.agents/skills/

5. Live dashboard webpage:
   "$bin" dashboard
EOF
}

echo "=== Delegate MCP Setup ==="
echo ""
echo "This script will:"
if [[ -x "$REPO_ROOT/delegate-mcp" ]]; then
  echo "  1. Copy local binary ($REPO_ROOT/delegate-mcp) -> $BIN_DIR/delegate-mcp"
else
  echo "  1. Download prebuilt binary ($REPO_SLUG @ $VERSION) -> $BIN_DIR/delegate-mcp"
fi
if [[ -d "$REPO_ROOT/skills" ]]; then
  echo "  2. Copy delegate-* skills ($REPO_ROOT/skills) -> $SKILLS_HOME"
else
  echo "  2. Download delegate-* skills bundle -> $SKILLS_HOME"
fi
echo "  3. Prompt for your local model endpoint/ID and write $BIN_DIR/config.json (chmod 600)"
if [[ "$MANUAL_ONLY" -eq 1 ]]; then
  echo "  4. Print manual agent config snippets without editing any agent files (--manual)"
else
  echo "  4. Ask which coding agents (Claude Code, Antigravity, Codex, OpenCode) to configure"
fi
echo ""

if [[ "$AUTO_YES" -ne 1 ]]; then
  read -r -p "Proceed? [y/N]: " CONFIRM
  case "$CONFIRM" in
    y|Y|yes|YES) ;;
    *)
      echo "Setup cancelled. No files were modified."
      exit 0
      ;;
  esac
  echo ""
fi

BIN_PATH="$(install_binary)"
echo "Installed binary: $BIN_PATH"
install_canonical_skills

read -r -p "Local OpenAI-compatible chat URL [http://127.0.0.1:8080/v1/chat/completions]: " CHAT_URL
CHAT_URL="${CHAT_URL:-http://127.0.0.1:8080/v1/chat/completions}"

read -r -p "Model ID [local-helper]: " MODEL_ID
MODEL_ID="${MODEL_ID:-local-helper}"

write_config_json "$CHAT_URL" "$MODEL_ID"

if [[ "$MANUAL_ONLY" -eq 1 ]]; then
  print_manual_snippets "$BIN_PATH"
  exit 0
fi

cat <<'EOF'

Select which coding agents to configure (comma-separated, e.g. 1,2 or 'all' or 'manual'):
  1) Claude Code
  2) Antigravity
  3) Codex
  4) OpenCode
  5) Manual only (print config snippets without editing files)
EOF
read -r -p "Selection [all]: " CHOICE
CHOICE="${CHOICE:-all}"

if [[ "$CHOICE" == "5" || "$CHOICE" == "manual" ]]; then
  print_manual_snippets "$BIN_PATH"
  exit 0
fi

if [[ "$CHOICE" == "all" ]]; then
  CHOICE="1,2,3,4"
fi

IFS=',' read -ra ITEMS <<< "$CHOICE"
for raw in "${ITEMS[@]}"; do
  item="$(echo "$raw" | tr -d ' ')"
  case "$item" in
    1|claude)
      echo "Configuring Claude Code..."
      install_skills_to "$HOME/.claude/skills"
      if command -v claude >/dev/null 2>&1; then
        claude mcp add --scope user delegate-helper -- "$BIN_PATH" || echo "  ! Run 'claude mcp add' manually (see README)."
      else
        echo "  ! 'claude' CLI not found; add delegate-helper to ~/.claude.json manually."
      fi
      ;;
    2|antigravity|agy)
      echo "Configuring Antigravity..."
      install_skills_to "$HOME/.gemini/config/skills"
      cfg="$HOME/.gemini/config/mcp_config.json"
      mkdir -p "$(dirname "$cfg")"
      if command -v jq >/dev/null 2>&1; then
        tmp="$(mktemp)"
        if [[ -f "$cfg" ]]; then
          jq --arg bin "$BIN_PATH" \
            '.mcpServers["delegate-helper"] = {command: $bin, args: [], disabled: false}' \
            "$cfg" > "$tmp" && mv "$tmp" "$cfg"
        else
          jq -n --arg bin "$BIN_PATH" \
            '{mcpServers: {"delegate-helper": {command: $bin, args: [], disabled: false}}}' \
            > "$cfg"
        fi
        echo "  + Updated $cfg"
      else
        echo "  ! jq not found; add delegate-helper to $cfg manually."
      fi
      ;;
    3|codex)
      echo "Configuring Codex..."
      install_skills_to "$HOME/.codex/skills"
      cfg="$HOME/.codex/config.toml"
      mkdir -p "$(dirname "$cfg")"
      if [[ -f "$cfg" ]] && grep -q '^\[mcp_servers\.delegate-helper\]' "$cfg"; then
        echo "  = [mcp_servers.delegate-helper] already exists in $cfg (update manually if needed)"
      else
        cat >> "$cfg" <<EOF

[mcp_servers.delegate-helper]
tool_timeout_sec = 315
command = "$BIN_PATH"
args = []
EOF
        echo "  + Appended [mcp_servers.delegate-helper] to $cfg"
      fi
      ;;
    4|opencode)
      echo "Configuring OpenCode..."
      install_skills_to "$HOME/.agents/skills"
      cfg="$HOME/.config/opencode/opencode.json"
      mkdir -p "$(dirname "$cfg")"
      if command -v jq >/dev/null 2>&1; then
        tmp="$(mktemp)"
        if [[ -f "$cfg" ]]; then
          jq --arg bin "$BIN_PATH" \
            '.mcp.servers["delegate-helper"] = {type: "local", command: [$bin]}' \
            "$cfg" > "$tmp" && mv "$tmp" "$cfg"
        else
          jq -n --arg bin "$BIN_PATH" \
            '{mcp: {servers: {"delegate-helper": {type: "local", command: [$bin]}}}}' \
            > "$cfg"
        fi
        echo "  + Updated $cfg"
      else
        echo "  ! jq not found; add delegate-helper to $cfg manually."
      fi
      ;;
    *)
      echo "Skipping unknown selection: $item"
      ;;
  esac
done

echo ""
echo "Setup complete! Restart your agent sessions to load delegate-helper."
echo "Edit $BIN_DIR/config.json anytime to change endpoint/model without touching agent configs."
echo "Optional live dashboard: $BIN_PATH dashboard"
