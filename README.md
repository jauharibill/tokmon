# tokmon

A terminal dashboard for AI token usage: cost per call, usage charts, and remaining
usage limits. It reads the logs that AI tools write on this Mac. It needs no API key and
sends nothing anywhere, except `tokmon prices update` (downloads prices from GitHub) and
`--claude-oauth` (calls api.anthropic.com).

| Source | Location | What is read |
|---|---|---|
| Claude Code | `~/.claude/projects/**/*.jsonl` (including subagents) | tokens per response, 5m/1h cache, fast mode, advisor-tool sub-calls |
| Codex CLI | `~/.codex/sessions/**/*.jsonl` | `token_usage_record` per response (falls back to `token_count`), **5h/weekly limits** |
| opencode | `~/.local/share/opencode/opencode.db` | assistant messages (via `sqlite3 -readonly`) |

Gemini CLI is not included: its chat logs on this machine contain no token data.

## Usage

```bash
go build -o bin/tokmon ./cmd/tokmon      # or: go install ./cmd/tokmon
./bin/tokmon                             # interactive dashboard
./bin/tokmon --once --since 7d           # text summary (good for cron/statusline)
./bin/tokmon --once --since month --provider codex
./bin/tokmon prices update               # refresh prices from LiteLLM
```

Dashboard keys: `1-4`/`tab` switch tabs · `r` range (today/7d/30d/90d/all, shown top
right and applied to every tab: Overview chart, Calls, Charts cost panel, Breakdown;
`today` = cost per hour, `all` = from the first call, several days per bar if needed) · `p` provider ·
`u` refresh · `q` quit. In **Calls**: `↑↓` move, `/` filter, `s` sort (time/cost/tokens),
`enter` call details, `esc` clear. In **Charts**: `←/→` select a day, `[`/`]` select an
hour, `t` back to now (the ▲ marker and the ▶ line show the exact cost, tokens and calls
for that day/hour); `v` toggles between one panel per provider (each with its own scale)
and a single stacked chart.

Every chart states its axes ("Y: USD per day · X: date"), uses round Y ticks with a 0
baseline, and prints the value under each daily bar when there is room.

Tabs: **Overview** (cost cards, limit gauges, daily cost chart), **Calls** (table of every
call), **Charts** (per provider: tokens per hour over 24h and cost per day, each with its own
scale; idle providers collapse to one line), **Breakdown** (by model and by
project). Data refreshes every 5 seconds; only changed files are re-parsed, and the
cache lives at `~/Library/Caches/tokmon/state.gob`.


Exact Claude limits call Anthropic's usage endpoint at most once every 5
minutes, shared by every tokmon process (dashboard, `--once`, statusline,
doctor) through `~/Library/Caches/tokmon/claude_usage.json` (percentages
only, no token). After a 429 tokmon honours `Retry-After` or backs off
2 → 4 → 8 → 16 → 30 minutes and keeps showing the last exact values.
Change the interval with `"claude_oauth_interval_sec": 600` in the config
(minimum 60).

### Export and MCP (agents, Slack, Telegram)

```sh
tokmon export                         # JSON, last 7 days, to stdout
tokmon export --format text --range 30d
tokmon export --format png --range today        # dashboard image; prints its path
tokmon export --format png --out usage.png --provider claude-code
```

Ranges: `today` (per hour), `7d`, `30d`, `90d` (per day), `all` (from the first call,
several days per bar when needed) — the same buckets as the dashboard. Project paths
are left out unless `--projects` is given (they can name clients). The image and
JSON carry the cost basis note; unpriced models are listed and excluded from costs.
In the dashboard: `m` → Export overview.

`tokmon mcp` is an MCP server on stdio with four read-only tools:

| tool | returns |
|---|---|
| `usage_overview` | text summary + PNG dashboard (cost and tokens per hour/day by provider, limits, top models) |
| `usage_data` | the same report as JSON (`structuredContent`) |
| `usage_limits` | Claude 5h/weekly and Codex windows with reset time and freshness |
| `recent_calls` | latest calls with model, tokens and cost |

It never reads the Keychain or calls Anthropic on its own: Claude limits come from the
shared OAuth result the dashboard last fetched (labelled "as of"), else the estimate.
Pass `tokmon mcp --claude-oauth` to let tool calls refresh them (same 5-minute shared
cache and 429 backoff).

Register it (use the absolute path; agents may run without your shell PATH):

```sh
hermes mcp add tokmon -- ~/go/bin/tokmon mcp           # Hermes (Slack/Telegram gateway)
claude mcp add -s user tokmon -- ~/go/bin/tokmon mcp   # Claude Code
```

opencode (`~/.config/opencode/opencode.json`):

```json
{ "mcp": { "tokmon": { "type": "local", "command": ["/Users/you/go/bin/tokmon", "mcp"] } } }
```

In Hermes the chart arrives as an image block, which Hermes caches; it is posted to
Slack/Telegram when the agent's reply includes that attachment (the tool description
asks it to). Ask e.g. "how much AI usage this week? show the chart".

### Sources on/off

Switch Claude Code, Codex or opencode off when you don't want them read or
shown (a source that is off is not scanned; its cached data is kept, so
switching it back on is instant).

```sh
tokmon sources                      # show which are on
tokmon sources off codex            # saved to ~/.config/tokmon/config.json
tokmon sources on claude opencode   # names: claude, codex, opencode, all
tokmon sources toggle opencode
tokmon --sources claude,opencode    # this run only, nothing saved
```

In the dashboard press `S` (or `m` → Source: …) and enter or ←→ to flip a
source. The header shows `sources 2/3` while any source is off.

### Menu and diagnostics

Press `m` in the dashboard for the menu: range, provider, Claude limits
(estimate ↔ exact via OAuth), the Claude 5h budget, chart view, refresh, price
update and **Diagnostics**. Press `?` for every keyboard shortcut. Settings
changed in the menu are saved to `~/.config/tokmon/config.json`.

`tokmon doctor` runs the same checks in the terminal, including the Claude OAuth
chain step by step (keychain → token → usage endpoint → response). The access
token is never printed.

## How to read the numbers

- **Cost = API-equivalent cost** (list price × tokens). On subscription plans (Claude
  Max/Pro, ChatGPT Plus) this is *not* what you are billed. It shows what the usage is
  worth.
- Prices come from LiteLLM (embedded copy, `internal/pricing/prices.json`). Claude prices
  were checked against Anthropic's table (Opus 5.5 $4/$20, cache read $0.20, 5m write
  1.25×, 1h write 2×, fast mode 2×).
- A model missing from the table (for example router aliases `frontier`, `round-robin`) is
  shown as `?` and **excluded** from totals; `--once` lists them. `*-free`/`:free` models =
  $0. For opencode, the cost the tool reports itself is used when it is > 0.
- Token semantics: Claude/opencode `input` excludes cache; for Codex/OpenAI
  `cached_input_tokens` is part of `input_tokens` and reasoning is part of `output`. tokmon
  normalizes all of these into disjoint fields, so nothing is double counted.

## Limits

- **Codex**: exact, taken from the latest `rate_limits` in the logs (5h and weekly window +
  reset time). If the window has reset since the last log, it shows "no data since …"
  (unknown, not 0%). Sessions through a proxy (9router) do not record limits.
- **Claude**: by default an *estimate*. The current 5-hour block (starting at the hour of
  the first call after the previous block ended) with its tokens and cost. Only native
  `claude-*` models count; router traffic (`cc/…`, `round-robin`, GPT) is ignored. For a
  percentage, set a limit in `~/.config/tokmon/config.json` (see `config.example.json`).
- `--claude-oauth` (**experimental, untested**): reads the Claude Code OAuth token from
  the Keychain at runtime (never printed or stored) and calls
  `api.anthropic.com/api/oauth/usage`. That endpoint is not documented; if it fails,
  tokmon falls back to the estimate.

## Development

```bash
go test ./...
TOKMON_SNAPSHOT=1 go test ./internal/tui -run Snapshot -v   # render every tab against real logs
```
