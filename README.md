# tokmon: AI token usage, cost and limits dashboard for Claude Code, Codex, opencode and more

[![Release](https://img.shields.io/github/v/release/jauharibill/tokmon)](https://github.com/jauharibill/tokmon/releases/latest)
[![Homebrew](https://img.shields.io/badge/homebrew-jauharibill%2Ftap%2Ftokmon-orange)](https://github.com/jauharibill/homebrew-tap)
[![Go](https://img.shields.io/github/go-mod/go-version/jauharibill/tokmon)](go.mod)
[![MCP server](https://img.shields.io/badge/MCP-server-8A63D2)](docs/MCP.md)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![Website](https://img.shields.io/badge/website-tokmon.bill.web.id-E3A57C)](https://tokmon.bill.web.id)

A terminal dashboard for AI token usage: cost per call, usage charts and remaining
usage limits for **Claude Code**, **Codex CLI**, **opencode**, **pi**, **omp**,
**Copilot CLI**, **Hermes**, **Kilo Code**, **Cline**, **Qwen Code** and **DeepSeek
Harness**. It reads the logs those tools already write on your machine, so it
needs no API key and never uploads your usage. It only goes online for three things:
- `tokmon prices update`, which downloads prices from GitHub;
- the optional exact Claude limits, which call api.anthropic.com, and the optional
  per-account Codex limits, which call chatgpt.com;
- a daily check for a new tokmon release, one GET to the GitHub API that sends no data
  ([turn it off](#updates)).

Agents can use it too. `tokmon mcp` is an MCP server that returns a usage summary and
a chart image, so Claude Code, Claude Desktop, Codex, opencode, pi, omp, Copilot CLI
or Hermes (in Slack and Telegram) can answer "how much did I use this week?" with the
chart.

![Overview tab](docs/screenshots/overview.png)

<sub>All screenshots use made-up demo data (`internal/demo`), not real usage.</sub>

| Charts: one panel per provider | Calls: every request |
|---|---|
| ![Charts tab](docs/screenshots/charts.png) | ![Calls tab](docs/screenshots/calls.png) |
| **Breakdown: by model and project** | **Menu (`m`)** |
| ![Breakdown tab](docs/screenshots/breakdown.png) | ![Menu](docs/screenshots/menu.png) |

Short demo GIFs, rendered from the same demo data:

| Overview: ranges, live pulse, cost or tokens (`T`) | Charts: bar cursor, stacked view, cost or tokens |
|---|---|
| ![Overview demo](docs/demo/overview.gif) | ![Charts demo](docs/demo/charts.gif) |

The image that `tokmon export --format png` writes, and that the MCP tool sends to
agents and chat:

![Exported overview image](docs/screenshots/export-30d.png)

## Install

**With an agent.** Paste this into Claude Code, Codex, opencode or any agent that can
run commands:

```text
Read https://tokmon.bill.web.id/install.md and install tokmon.
```

(In Indonesian: `Baca https://tokmon.bill.web.id/install.md lalu install tokmon.`) The
[guide](docs/install.md) has the agent check the machine, install, verify, and ask you
before it installs Go, changes `PATH`, or registers the MCP server. If the site is
down, point the agent at
`https://raw.githubusercontent.com/jauharibill/tokmon/main/docs/install.md` instead.

**By hand**, pick one:

```bash
brew install jauharibill/tap/tokmon                          # Homebrew, macOS or Linux
go install github.com/jauharibill/tokmon/cmd/tokmon@latest   # Go 1.21+ (fetches the 1.27 toolchain)
tokmon                                                       # open the dashboard
```

On Debian or Ubuntu, from the apt repository:

```bash
curl -fsSL https://tokmon.bill.web.id/deb/tokmon.asc \
  | sudo tee /etc/apt/keyrings/tokmon.asc >/dev/null
echo "deb [signed-by=/etc/apt/keyrings/tokmon.asc] https://tokmon.bill.web.id/deb stable main" \
  | sudo tee /etc/apt/sources.list.d/tokmon.list
sudo apt update && sudo apt install tokmon
sudo apt install --only-upgrade tokmon   # later, to update
```

Prebuilt binaries for macOS and Linux (arm64, amd64) and `.deb` packages are on the
[releases page](https://github.com/jauharibill/tokmon/releases/latest), with SHA-256
checksums. `tokmon version` prints the installed version.

Or from a clone: `go build -o bin/tokmon ./cmd/tokmon`. opencode, Copilot CLI, Kilo Code
and Hermes support need the `sqlite3` CLI, which is preinstalled on macOS.

| Source | Location | What is read |
|---|---|---|
| Claude Code | `~/.claude/projects/**/*.jsonl` (including subagents) | tokens per response, 5m/1h cache, fast mode, advisor-tool sub-calls |
| Codex CLI | `~/.codex/sessions/**/*.jsonl` | `token_usage_record` per response (falls back to `token_count`), **5h/weekly limits** |
| opencode | `~/.local/share/opencode/opencode.db` | assistant messages with created/completed times for speed (current `session_message` and older `message` schema, via `sqlite3 -readonly`) |
| pi | `~/.pi/agent/sessions/**/*.jsonl` | assistant messages, each with its token counts, duration and the cost pi computes itself |
| omp | `~/.omp/agent/sessions/**/*.jsonl` | the same session format as pi, duration in seconds (omp is a fork) |
| Copilot CLI | `~/.copilot/session-store.db` | one row per model call in `assistant_usage_events` (via `sqlite3 -readonly`) |
| Hermes | `~/.hermes/state.db` and `~/.hermes/profiles/*/state.db` | `session_model_usage` rows per session and model (via `sqlite3 -readonly`) |
| Kilo Code | `~/.local/share/kilo/kilo.db` | assistant messages in `message` / `session_message` (via `sqlite3 -readonly`) |
| Cline | `~/.cline/data/sessions/*/*.messages.json` | assistant messages with per-call token metrics |
| Qwen Code | `~/.qwen/usage/token-usage-*.jsonl` | one record per API response (falls back to `usage_record.jsonl` or chat transcripts) |
| DeepSeek Harness | `~/.dsh/sessions/*/*/session.v4.jsonl.zstd` | assistant message usage in zstd-compressed session logs |

Gemini CLI and Qoder are not included: their local logs carry no token data.
`tokmon doctor` says so for the ones it finds on your machine.

## Usage

```bash
tokmon                                   # interactive dashboard
tokmon --once --since 7d                 # text summary (cron, statusline)
tokmon --once --since month --provider codex
tokmon export --format png --range 30d   # dashboard image (see below)
tokmon mcp                               # MCP server for agents (see below)
tokmon doctor                            # check every source and the Claude OAuth chain
tokmon sources off codex                 # switch a source off (saved)
tokmon prices update                     # refresh prices from LiteLLM
tokmon update                            # install the latest release (see Updates)
```

### Dashboard

There are four tabs. Charts update in real time: tokmon watches the log
directories and re-reads within about a second of new activity (plus a 5-second
fallback poll), and only changed files are re-parsed (the cache is at
`~/Library/Caches/tokmon/state.gob`). The newest bar and the live badge pulse
so you can tell the chart is live even when nothing arrives.

- **Overview**: cost cards (today, 7 days, month, all time), limit gauges, and cost per
  minute/hour/day for the selected range (`T` shows tokens instead of cost).
- **Calls**: a table of every call, with **speed** (output tokens per second, `—` when
  the tool logs no duration). `/` filters, `s` sorts by time, cost or tokens, `enter`
  shows details.
- **Charts**: one panel per provider, each with its own scale. Each panel has tokens per
  hour over the last 24h and cost for the selected range. `←/→` selects a bar and `[`/`]`
  selects an hour; the ▶ line shows the exact cost, tokens and calls. `v` switches to a
  single stacked chart. `T` (or the menu) switches the graphs between cost (USD) and
  total tokens — handy for free-tier models, whose cost is always zero.
- **Breakdown**: usage by model and by project.

| Key | Action |
|---|---|
| `1`–`4`, `tab` | switch tab |
| `r` | range: `1h` (rolling last hour, per minute), `6h` (last 6 hours, per 5 minutes), `24h` (last 24 hours, per hour), `7d`, `30d`, `90d` (per day), `all` (from the first call, several days per bar if needed). The range in the header applies to every tab and chart; it starts at `30d`. |
| `p` | provider filter |
| `T` | chart metric: cost (USD) or total tokens |
| `S` | switch sources on/off |
| `U` | updates: check, install, restart (opens menu → Updates) |
| `m` | menu |
| `?` | all shortcuts |
| `u` | refresh now |
| `q` | quit |

The **menu** (`m`) has range, provider, sources, Claude limits (estimate or exact
OAuth), Codex limits (logs or the per-account usage API), the Claude 5h budget, chart view, refresh, price update, **Updates**,
**Export overview** (PNG + JSON) and **Diagnostics**. Settings are saved to
`~/.config/tokmon/config.json`.

Every chart labels its axes (for example "Y: USD per day · X: date"), uses round Y
ticks from 0, and prints the value of each bar when there is room.

### Export

```bash
tokmon export                                   # JSON, last 30 days, to stdout
tokmon export --format text --range 30d         # plain text, readable in chat
tokmon export --format png --range 24h          # image under ~/Library/Caches/tokmon/exports; prints the path
tokmon export --format png --out usage.png --provider claude-code
```

All formats contain the same report:
- totals, per provider and top models;
- cost, tokens and calls per hour or day, split by provider;
- limits, with their source and age;
- the models without a price.

Project paths are left out unless you pass `--projects`, because they can name
clients. Export never reads the Keychain.

### MCP server (agents, Slack, Telegram)

```bash
claude mcp add -s user tokmon -- "$(go env GOPATH)/bin/tokmon" mcp   # Claude Code
hermes mcp add tokmon -- "$(go env GOPATH)/bin/tokmon" mcp           # Hermes (Slack/Telegram)
```

There are four read-only tools. The three usage tools attach the dashboard chart by
default (`image: false` turns it off); `recent_calls` returns text.

| Tool | Returns |
|---|---|
| `usage_overview` | text summary and the dashboard image |
| `usage_data` | the report as JSON, plus the image |
| `usage_limits` | Claude and Codex limit windows, plus the image |
| `recent_calls` | the latest calls |

**[MCP tutorial →](docs/MCP.md)** covers:
- setup for Claude Code, Claude Desktop, Codex, opencode and Hermes;
- testing the server by hand;
- example prompts;
- troubleshooting;
- posting the chart to Slack or Telegram without an agent.

### Sources on/off

Switch a source off when you don't want it read or shown. A source that is off is not
scanned, but its cached data is kept, so switching it back on is instant.

```bash
tokmon sources                      # show which are on
tokmon sources off codex            # saved to ~/.config/tokmon/config.json
tokmon sources on claude opencode   # names: claude, codex, opencode, pi, omp, copilot, hermes, kilocode, cline, qwen, deepseek, all
tokmon sources toggle opencode
tokmon --sources claude,opencode    # this run only, nothing saved
```

### Updates

tokmon checks GitHub for a new release at most once a day. The result is cached in
`~/Library/Caches/tokmon/update.json` (`~/.cache/tokmon/` on Linux) and shared by
every tokmon process. When a newer version exists:
- the dashboard shows `update vX.Y.Z` in the header and a one-time notice;
- `tokmon --once` prints a line to stderr. It only reads the cache and never goes
  online.

To install it, press `U` (or `m` → **Updates**) → `enter`, or run `tokmon update`. The
help panel (`?`) shows the update status too. tokmon
reinstalls itself the way it was installed:

| Installed with | Update runs |
|---|---|
| Homebrew | `brew update` then `brew upgrade jauharibill/tap/tokmon` |
| `go install` | `go install github.com/jauharibill/tokmon/cmd/tokmon@vX.Y.Z` into the same folder |
| Release binary | downloads the archive, checks its SHA-256 against `checksums.txt`, and replaces the binary |
| apt (`.deb`) | `sudo apt update && sudo apt install --only-upgrade tokmon` |

After an install, press `enter` on **Updates** again to restart the dashboard into the
new version.

```bash
tokmon update --check        # only check, print what would run
tokmon update --auto off     # no daily check (also: m → Updates → ←/→)
```

You can also set `"update_check": false` in the config, or `TOKMON_NO_UPDATE_CHECK=1`.
`tokmon doctor` shows the version, the install method and the latest release.

## FAQ

**How much am I spending on Claude Code?**
Run `tokmon`. The Overview tab shows tokens and cost for today, 7, 30 or 90 days,
and the Calls tab lists every request with its own cost. `tokmon --once --since 7d`
prints the same as text.

**How much of my Claude Code 5-hour limit is left?**
By default tokmon estimates the current 5-hour block from your logs. For the exact
percentages Claude Code shows, turn on `m` → Claude limits (see [Limits](#limits)).
Codex 5-hour and weekly limits are read exactly from its logs.

**Does tokmon need an API key or upload my usage?**
No. It reads the logs Claude Code, Codex CLI, opencode, pi, omp, Copilot CLI, Hermes,
Kilo Code, Cline, Qwen Code and DeepSeek Harness already write on your machine. The only network calls are listed at the top of
this README, and each can be turned off.

**My bill is lower than the cost tokmon shows. Why?**
tokmon shows the API list price of your tokens. On Claude Pro/Max or ChatGPT
Plus/Pro you pay the subscription instead; see
[How to read the numbers](#how-to-read-the-numbers).

**Can Claude Code or a chat bot answer "how much did I use this week?"**
Yes. `tokmon mcp` is an MCP server that returns a usage summary and the dashboard
chart, see [MCP server](#mcp-server-agents-slack-telegram).

**Is this the `tokmon` on npm or another Homebrew formula?**
No. Several unrelated projects use the name. This one is written in Go and installs
with `brew install jauharibill/tap/tokmon` or
`go install github.com/jauharibill/tokmon/cmd/tokmon@latest`.

## How to read the numbers

- **Cost is the API-equivalent cost** (list price × tokens). On subscription plans
  (Claude Pro/Max, ChatGPT Plus/Pro) this is *not* what you are billed; it shows what
  the usage is worth.
- **Prices** come from LiteLLM (an embedded copy in `internal/pricing/prices.json`;
  refresh it with `tokmon prices update`). Claude prices were checked against
  Anthropic's table: Opus 5.5 is $4/$20 per MTok, cache read $0.20, 5-minute cache write
  1.25×, 1-hour cache write 2×, fast mode 2×.
- **Models without a price**, such as router aliases like `frontier`, show as `?` and
  are **excluded** from totals. Exports list them. Models named `*-free` or `:free`
  cost $0. For opencode, pi, omp, Kilo Code, Cline and Hermes, the cost the tool reports
  itself is used when it is above 0. Copilot CLI's own figure is in credits (nano AIU),
  not USD, so list prices are applied instead.
- **Token semantics differ by tool.**
  - Claude, opencode, pi, omp, Kilo Code, Hermes and DeepSeek Harness report `input`
    without cache.
  - Codex, Copilot, Cline and Qwen (OpenAI/Gemini semantics) include cached tokens in
    `input`, and reasoning tokens in `output`.
  - tokmon normalises all of these into separate, non-overlapping fields, so nothing
    is counted twice.

## Limits

- **Codex** limits are exact, taken from the latest `rate_limits` in the logs: the 5h
  and weekly windows and their reset times. If a window has reset since the last log,
  tokmon shows "no data since …" (unknown, not 0%).
- **Claude** limits are an *estimate* by default: the current 5-hour block with its
  tokens and cost. For a percentage, set `claude_block_cost_limit` in the config, or
  use `m` → Claude 5h budget.
- **Exact Claude limits** are available through `m` → Claude limits or
  `--claude-oauth`. tokmon reads Claude Code's OAuth token from the macOS Keychain at
  runtime and calls Anthropic's usage endpoint (`/api/oauth/usage`).
  - The token is never printed or stored.
  - The call is made at most once every 5 minutes, shared by every tokmon process.
  - After a 429, tokmon follows `Retry-After` or waits 2 → 4 → 8 → 16 → 30 minutes, and
    keeps showing the last values meanwhile.
  - The interval is set by `"claude_oauth_interval_sec"` in the config.
  - Each account reads only its own Keychain item, so one account's limits are never
    shown under another's name.
- **Diagnostics:** `tokmon doctor` checks the OAuth chain step by step (Keychain →
  token → endpoint → response), for every account.

### Several accounts

tokmon shows exact limits for each Claude Code and Codex account on the machine, one
row per account, for example `claude-code (work) 5h`.

- **Which accounts.** Each account is a config directory: `CLAUDE_CONFIG_DIR` for
  Claude Code and `CODEX_HOME` for Codex. `main` is the default `~/.claude` or
  `~/.codex`. The others come from:
  - [aswap](https://github.com/jauharibill/aswap) profiles, read from
    `~/.aswap/config.json`;
  - an `"accounts"` list in `~/.config/tokmon/config.json`:

    ```json
    "accounts": [
      {"provider": "claude", "name": "work", "dir": "~/claude-work"},
      {"provider": "codex",  "name": "side", "dir": "~/codex-side"}
    ]
    ```
- **Claude.** This needs exact limits on (`m` → Claude limits). Claude Code keeps the
  login for `CLAUDE_CONFIG_DIR=<dir>` in the Keychain item
  `Claude Code-credentials-<first 8 hex of sha256(dir)>`. macOS asks once per account
  for access; choose **Always Allow**.
- **Codex.** Turn this on with `m` → Codex limits, or `"codex_usage_api": true` in the
  config. tokmon reads each account's login from `<CODEX_HOME>/auth.json`, or from the
  `Codex Auth` Keychain item. It then calls the usage endpoint that Codex's `/status`
  uses (`chatgpt.com/backend-api/wham/usage`). This is **experimental**: the endpoint
  is undocumented. With it off, Codex limits come from the newest log. When several
  accounts share one `sessions/` folder, as aswap profiles do, that row is labelled
  `last used`.
- **Tokens are never refreshed by tokmon.** A refresh could sign Claude Code or Codex
  out. If an account's token has expired, tokmon shows its last values with their
  time. Run the tool on that account once (for example `aswap run --profile work`) and
  tokmon picks up the new token.
- **The 5h estimate is per machine, not per account.** Profiles that share
  `projects/` write to the same logs, so with several Claude accounts the estimate row
  reads `claude-code (all accounts)`.

## Development

```bash
go test ./...
TOKMON_SNAPSHOT=1 go test ./internal/tui -run Snapshot -v                        # render every tab against your logs
TOKMON_SCREENSHOTS=docs/screenshots go test ./internal/tui -run Screenshots -count=1   # README images from demo data
TOKMON_VIDEOS=/tmp/tokmon-frames go test ./internal/tui -run Videos -count=1      # demo GIF frames (assemble with ffmpeg)
TOKMON_DEMO_HOME=/tmp/demo go test ./internal/demo -run Write && HOME=/tmp/demo tokmon   # try tokmon on demo data
```

The demo GIFs in `docs/demo/` come from the frames of `TestVideos`, assembled with
ffmpeg (palettegen + paletteuse, 10 fps, 1000 px wide).

The website lives in `site/` (static HTML/CSS, no JS); `sh site/build.sh` assembles it
with `docs/install.md`, `docs/MCP.md` and the screenshots. Deploy notes: `site/README.md`.

## Related

- [aswap](https://github.com/jauharibill/aswap): when Claude Code, Codex CLI or
  OpenCode hits its usage limit, continue the same session on your next account.
  tokmon shows the limits of every aswap profile.

## License

[MIT](LICENSE)
