# tokmon MCP tutorial

`tokmon mcp` runs tokmon as an [MCP](https://modelcontextprotocol.io) server over
stdio. Any MCP client can then ask "how much AI did I use this week?" and get:
- the dashboard image (attached by default);
- a text summary;
- and the raw numbers as JSON.

This covers agents in a terminal (Claude Code, Codex, opencode), desktop apps (Claude
Desktop) and chat gateways (Hermes in Slack or Telegram).

![Image returned by usage_overview](screenshots/export-30d.png)

<sub>Demo data.</sub>

## 1. Install and find the path

```bash
go install github.com/jauharibill/tokmon/cmd/tokmon@latest
echo "$(go env GOPATH)/bin/tokmon"      # e.g. /Users/you/go/bin/tokmon
```

Register tokmon with this **absolute path**. Agents and gateways often start servers
without your shell's `PATH`, so a bare `tokmon` may not be found.

## 2. Check the server by hand

MCP over stdio is one JSON-RPC message per line. This starts the server, initialises
it, and asks for the 7-day overview:

```bash
TOKMON="$(go env GOPATH)/bin/tokmon"
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"manual","version":"1"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"usage_overview","arguments":{"range":"7d","image":false}}}' \
| "$TOKMON" mcp
```

You should get three JSON lines:
1. `serverInfo` with `"name":"tokmon"`;
2. the four tools;
3. the summary text, starting with `tokmon · all providers · last 7 days`.

`"image":false` is only there to keep this hand test to text. Leave it out and the
reply also carries a base64 PNG block that most clients show inline.

Warnings go to stderr, never stdout. To keep them, run `"$TOKMON" mcp 2>tokmon-mcp.log`.

## 3. Connect your client

### Claude Code

```bash
claude mcp add -s user tokmon -- "$(go env GOPATH)/bin/tokmon" mcp
claude mcp list                     # lists tokmon with its command
```

`-s user` makes tokmon available in every project. Inside a session, `/mcp` shows its
status and tools. The terminal shows the text summary. The image is also saved, and
its path is in the text, so you can open it.

### Claude Desktop

Edit `~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "tokmon": { "command": "/Users/you/go/bin/tokmon", "args": ["mcp"] }
  }
}
```

Restart Claude Desktop. The chart is shown inline in the conversation.

### Codex CLI

Add this to `~/.codex/config.toml`:

```toml
[mcp_servers.tokmon]
command = "/Users/you/go/bin/tokmon"
args = ["mcp"]
```

### opencode

Add this to `~/.config/opencode/opencode.json`:

```json
{
  "mcp": {
    "tokmon": { "type": "local", "command": ["/Users/you/go/bin/tokmon", "mcp"], "enabled": true }
  }
}
```

### Hermes (Slack and Telegram)

```bash
hermes mcp add tokmon -- "$(go env GOPATH)/bin/tokmon" mcp   # answer "y" to enable all 4 tools
hermes mcp test tokmon                                        # ✓ Connected · Tools discovered: 4
```

Open sessions pick the new server up on their own; the gateway does not need a
restart.

In Slack or Telegram, ask Hermes something like *"berapa usage AI minggu ini? kirim
chart-nya"*. Hermes saves the image block from `usage_overview` and posts it as a
native image **when the agent's reply includes that attachment**. The tool description
asks the agent to include it. If you only get text, ask again with "attach the chart
image".

### Any other MCP client

Use the stdio command `/path/to/tokmon` with the argument `mcp`. The server speaks the
MCP protocol versions `2025-06-18`, `2025-03-26` and `2024-11-05`.

## 4. Tools

All tools are read-only. `range` is one of:
- `1h`: per minute over the last hour;
- `6h`: per 5 minutes over the last 6 hours;
- `24h`: per hour over the last 24 hours;
- `7d`, `30d` (the default), `90d`: per day;
- `all`: from the first call, with several days per bar when needed.

`provider` is `claude-code`, `codex`, `opencode`, `pi`, `omp`, `copilot`, `hermes`, `kilocode`, `cline`, `qwen`, `deepseek`, or empty for all.

| Tool | Arguments | Returns |
|---|---|---|
| `usage_overview` | `range`, `provider`, `projects`, `image` (default true) | summary text and a 1200 px PNG. The PNG has cost and tokens per minute/5 minutes/hour/day stacked by provider, totals, provider share, limits and top models. The image is also saved under `~/Library/Caches/tokmon/exports/` (newest 20 are kept). |
| `usage_data` | `range`, `provider`, `projects`, `image` (default true) | the report as JSON text and in `structuredContent`: `totals`, `providers`, `models`, `series.points[]` (each with a `by_provider` split), `limits`, `unpriced_models`, `cost_basis` — plus the same PNG as a second block. The first text block stays pure JSON. |
| `usage_limits` | `range` (chart only, default `30d`), `image` (default true) | Claude 5h/weekly and Codex windows with `account` (when known, e.g. `main`, `work`), `used_pct`, `resets_at`, `source` (`exact` or `estimate`) and `as_of`, plus the chart for that range. With several accounts there is one window per account (README, "Several accounts"). |
| `recent_calls` | `limit` (1–200, default 20), `provider`, `model` (substring), `projects` | the latest calls with time, model, tokens and cost |

Every usage tool sends the chart image by default, so an agent in Slack or Telegram
gets a picture whichever tool it picks. Pass `image: false` for text or JSON only.

The JSON report has the same shape as `tokmon export --format json`. Scripts and agents
can rely on the same fields.

## 5. Example prompts

- "How much AI usage today? Show the chart."
- "Compare Claude Code and Codex cost over the last 30 days."
- "Which model cost the most this month?" (uses `usage_data` with `range: 30d`)
- "How much of my Claude 5-hour limit is left, and when does it reset?"
- "List my last 10 Codex calls."
- "Break down this week's usage by project." Only ask this in a private chat: it sets
  `projects: true`, and project paths may name clients.

## 6. Claude limits, Keychain and privacy

- **The server never reads the macOS Keychain or calls Anthropic by default.** A
  headless server started by a gateway must not hang on a Keychain prompt that nobody
  answers. Claude limits come from the last exact values the dashboard fetched (shown
  with "as of HH:MM"), or else from the log estimate.
- **The same goes for every account.** Per-account Claude and Codex limits come from
  the values the dashboard last fetched for that account.
- **To let tool calls refresh exact Claude limits**, register the server with
  `tokmon mcp --claude-oauth`.
  - It uses the same shared 5-minute cache and 429 backoff as the dashboard.
  - When `codex_usage_api` is on, it refreshes the Codex accounts too.
  - macOS asks once for Keychain access. Choose **Always Allow**.
  - Each rebuild of the binary asks again.
- **Project paths are excluded** unless `projects: true` is passed.
- **The image and text show costs and model names.** Mind who can read the channel you
  post them to.
- **Sources you switched off** (`tokmon sources off codex`) are hidden from every tool.
- **`--sources`** limits a single server, for example `tokmon mcp --sources claude`.

## 7. Without an agent: post the chart from a script

`tokmon export --format png` prints the path of the image it wrote. For example, to send
it with a Telegram bot from cron, with the token in an environment variable:

```bash
IMG="$(tokmon export --format png --range 24h)"
curl -s -F chat_id="$TELEGRAM_CHAT_ID" -F photo=@"$IMG" \
  -F caption="$(tokmon export --format text --range 24h | head -2)" \
  "https://api.telegram.org/bot$TELEGRAM_BOT_TOKEN/sendPhoto"
```

For Slack, upload the same file with a bot token: use `files.getUploadURLExternal`,
then `files.completeUploadExternal`, or the Slack CLI. Text-only alerts can post
`tokmon export --format text` to an incoming webhook inside a code block.

## 8. Troubleshooting

| Symptom | Fix |
|---|---|
| The tools don't show up | Register the absolute path (step 1). Then run step 2 by hand: if no JSON comes back, the command is wrong. |
| The chart doesn't appear in a terminal agent | Terminals can't show images. Use the text, or open the PNG path printed at the end of it. |
| The chart doesn't reach Slack/Telegram | Ask the agent to "attach the chart image". Hermes posts MCP images only when the reply includes them. Check `hermes mcp test tokmon`. |
| Claude limits say "estimate", or are old | The server doesn't fetch on its own (section 6). Open the dashboard with Claude limits set to OAuth, or use `--claude-oauth`. |
| `HTTP 429` in the limits | Anthropic is rate-limiting the usage endpoint. tokmon backs off and keeps the last values. `tokmon doctor` shows when it will try again. |
| A provider is missing | Check `tokmon sources` and `tokmon doctor`. The source may be off, or its logs may not exist. |
| Numbers differ from the dashboard | They shouldn't: both use the same range buckets. Check that the `range` and `provider` arguments match the dashboard header. |
