# Install tokmon (instructions for an AI agent)

You are an AI coding agent. The user asked you to install **tokmon**, a terminal
dashboard for AI token usage, cost and limits. It covers Claude Code, Codex CLI,
opencode, pi, omp, Copilot CLI, Hermes, Kilo Code, Cline, Qwen Code and DeepSeek
Harness, and works from the logs those tools write locally.

Follow these steps in order. Run the commands yourself and read their output.

Ask the user before you do any of the following:
- install software other than tokmon itself (for example Go);
- change shell startup files or `PATH`;
- register tokmon in an agent or app;
- turn on exact Claude limits (`claude_oauth`).

Never do any of the following:
- use `sudo`, except for the apt package manager commands in Route C (ask the user first);
- read Keychain items or credential files;
- print tokens.

Source: https://github.com/jauharibill/tokmon. Website: https://tokmon.bill.web.id.

## 1. Check the machine

```bash
uname -sm
brew --version 2>/dev/null | head -1 || echo "brew: not installed"
go version 2>/dev/null || echo "go: not installed"
command -v sqlite3 >/dev/null && echo "sqlite3: ok" || echo "sqlite3: missing"
command -v tokmon && tokmon version
```

- **OS.** tokmon is tested on **macOS**. Linux builds and should work, but is not
  tested; say so to the user. Exact Claude limits (step 6) only work on macOS.
- **sqlite3.** It is needed to read the databases of opencode, Copilot CLI, Kilo Code
  and Hermes, and is preinstalled on macOS. If it is missing, tokmon still works for
  the file-based sources.
- **tokmon already installed?** Update it the same way it was installed. If the path from
  `command -v tokmon` is inside `brew --prefix`, use route A; if `/var/lib/dpkg/info/tokmon.list`
  exists, use `sudo apt update && sudo apt install --only-upgrade tokmon`; otherwise use route B.

## 2. Install

Pick **one** route.

### Route A: Homebrew (macOS or Linux, no Go needed)

Use this when `brew` is installed.

```bash
brew install jauharibill/tap/tokmon      # updating: brew upgrade jauharibill/tap/tokmon
TOKMON="$(brew --prefix)/bin/tokmon"
```

### Route C: apt (Debian or Ubuntu, no Go needed)

Use this on Debian or Ubuntu when the system package manager is preferred. The
commands need `sudo`; **ask the user before running them**.

```bash
curl -fsSL https://tokmon.bill.web.id/deb/tokmon.asc \
  | sudo tee /etc/apt/keyrings/tokmon.asc >/dev/null
echo "deb [signed-by=/etc/apt/keyrings/tokmon.asc] https://tokmon.bill.web.id/deb stable main" \
  | sudo tee /etc/apt/sources.list.d/tokmon.list
sudo apt update && sudo apt install tokmon
TOKMON=/usr/bin/tokmon
```

Later updates: `sudo apt update && sudo apt install --only-upgrade tokmon`.
`tokmon update` detects an apt install and tells the user to run that command instead of
replacing the binary behind dpkg's back.

### Route B: Go

Use this when Go **1.21 or newer** is installed. The module needs Go 1.27, and Go 1.21+
downloads that toolchain on its own. If `go env GOTOOLCHAIN` prints `local`, put
`GOTOOLCHAIN=auto` in front of the install command.

```bash
go install github.com/jauharibill/tokmon/cmd/tokmon@latest
TOKMON="$(go env GOBIN)"; [ -n "$TOKMON" ] || TOKMON="$(go env GOPATH)/bin"; TOKMON="$TOKMON/tokmon"
```

If `command -v tokmon` prints nothing afterwards, the Go bin folder is not on `PATH`.
Tell the user the line they could add to their shell profile:
`export PATH="$PATH:$(go env GOPATH)/bin"`. Only add it yourself if they say yes.

### Neither Homebrew nor Go

**Stop and ask the user** which of these they want. Do not install anything yet.

1. **Install Homebrew** (https://brew.sh), then use route A.
2. **Install Go** (https://go.dev/dl/), then use route B.
3. **Download a prebuilt binary.** Releases are at
   https://github.com/jauharibill/tokmon/releases/latest, with archives
   `tokmon_<version>_<darwin|linux>_<arm64|amd64>.tar.gz` and a `checksums.txt` file.
   - Pick the archive that matches `uname -sm`.
   - Check its SHA-256 against `checksums.txt`.
   - Extract `tokmon` into a folder the user picks, for example `~/.local/bin`, and set
     `TOKMON` to that path.

### After any route

```bash
echo "$TOKMON"; "$TOKMON" version
```

Remember the absolute path in `$TOKMON`; the steps below use it, so they work even if
tokmon is not on `PATH`.

## 3. Verify

None of these commands touch the Keychain or the network.

```bash
"$TOKMON" sources                                  # which sources are on
"$TOKMON" export --format text --range 24h       # usage of the last 24 hours as plain text
```

The first command lists `claude-code`, `codex`, `opencode`, `pi`, `omp`, `copilot`, `hermes`, `kilocode`, `cline`, `qwen` and `deepseek` with on/off. The second
prints a summary starting with `tokmon · all providers · today`.

Zero calls is fine if the user has not used those tools on this machine today. Try
`--range 7d` to check further back.

Do **not** run `tokmon doctor` or `tokmon --claude-oauth` as part of the install. If exact
Claude limits are turned on, those commands read the macOS Keychain and a password
prompt appears.

## 4. Check the MCP server

tokmon can be an MCP server, so agents can ask it for usage and a chart. Check that it
answers:

```bash
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"install-check","version":"1"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
| "$TOKMON" mcp | cut -c1-120
```

Expect two JSON lines:
1. the first contains `"serverInfo"` and `"tokmon"`;
2. the second lists the tools `usage_overview`, `usage_data`, `usage_limits` and
   `recent_calls`.

## 5. Register the MCP server (ask first)

Ask the user which of these they want; do not register in apps they did not choose.
Always use the absolute path in `$TOKMON`, because agents often start servers without the
user's `PATH`.

| App | Command or config |
|---|---|
| Claude Code | `claude mcp add -s user tokmon -- "$TOKMON" mcp` |
| Hermes (Slack/Telegram) | `printf 'y\n' \| hermes mcp add tokmon -- "$TOKMON" mcp`, then `hermes mcp test tokmon` |
| Codex CLI | append to `~/.codex/config.toml`: `[mcp_servers.tokmon]`, `command = "<TOKMON>"`, `args = ["mcp"]` |
| opencode | in `~/.config/opencode/opencode.json`, under `"mcp"`: `"tokmon": {"type": "local", "command": ["<TOKMON>", "mcp"], "enabled": true}` |
| Claude Desktop | in `~/Library/Application Support/Claude/claude_desktop_config.json`, under `"mcpServers"`: `"tokmon": {"command": "<TOKMON>", "args": ["mcp"]}`, then restart the app |

Replace `<TOKMON>` with the actual path, not the variable name.

When editing a JSON or TOML file:
- read it first;
- merge into what is already there, never overwrite other servers;
- keep the file valid.

If `tokmon` is already registered, leave it as it is unless the path is wrong.

## 6. Optional: exact Claude limits (macOS, ask first)

By default tokmon *estimates* the Claude 5-hour limit from the logs. For exact
percentages, tokmon can read Claude Code's own login from the macOS Keychain and ask
Anthropic's usage endpoint.

This is the user's decision, and **the user turns it on themselves**:
- open the dashboard with `tokmon`, press `m`, and choose *Claude limits*;
- macOS then asks for Keychain access, and the user can choose *Always Allow*.

Do not enable it by editing the config, and do not trigger the Keychain prompt yourself.

## 7. Report to the user

Tell the user:
1. the installed path, the version (`"$TOKMON" version`), which route you used, and whether it is on `PATH`;
2. what step 3 showed: which sources are on, and today's call count or "no usage today";
3. whether the MCP check in step 4 passed;
4. which apps you registered tokmon in, if any. If you registered it, say that a new
   session or a restart of that app may be needed;
5. how to use it:
   - `tokmon` opens the dashboard: `m` is the menu, `?` shows the keys, `q` quits;
   - `tokmon export --format png --range 7d` writes a chart image and prints its path;
   - in an agent, ask "how much AI usage this week? show the chart".

## Update and uninstall

- **Update:** run `"$TOKMON" update`. It installs the latest release the same way
  tokmon was installed, and `"$TOKMON" update --check` only reports. For apt installs,
  run `sudo apt update && sudo apt install --only-upgrade tokmon`. If the installed
  version does not know `update` yet (v0.4.0), use `brew upgrade jauharibill/tap/tokmon`
  or run route B again.
- **Update check:** tokmon checks GitHub for a new release once a day. That is one GET
  request, and it sends no usage data. If the user wants it off, run
  `"$TOKMON" update --auto off`.
- **Uninstall:**
  1. Remove the binary: `brew uninstall tokmon` for route A, `sudo apt remove tokmon`
     for route C, otherwise `rm "$TOKMON"`.
  2. Remove tokmon's own config and cache, after asking the user. The config is
     `~/.config/tokmon/`. The cache is `~/Library/Caches/tokmon/` on macOS or
     `~/.cache/tokmon/` on Linux.
  3. Unregister it from each app (`claude mcp remove -s user tokmon`,
     `hermes mcp remove tokmon`, or delete the `tokmon` entry from the config file).
- **tokmon only reads other tools' logs**, so uninstalling it never touches
  Claude Code, Codex, opencode, pi, omp, Copilot CLI, Hermes, Kilo Code, Cline, Qwen
  Code or DeepSeek Harness data.

More: the MCP tutorial at https://github.com/jauharibill/tokmon/blob/main/docs/MCP.md.
