# Token Map for Claude Code

**See where your Claude Code tokens go — live, on your own computer.**

Token Map is a Claude Code plugin that watches every Claude Code session on your machine and turns it into a live dashboard in your browser. It shows how full each session's context window is, what is filling it, and what you can do to use fewer tokens.

Everything stays local: the dashboard listens on `127.0.0.1` only and sends nothing anywhere.

---

## What you get

**All sessions at a glance**
- A card for every active session: tokens in context right now, how full the context window is (200k or 1M, picked per session), the trend, number of model calls and subagents (and how many are running)
- Tokens processed and output tokens across all sessions, for the time you pick: **3 h · 12 h · 1 day · 3 days · 7 days · All** (the last 30 days, which is how long Claude Code keeps session files by default)
- **Pinned sessions** — pin up to 4 sessions to watch them side by side, each updating live with its context, trend, top context eaters and subagents

**Deep dive into one session**
- **Subagents** — a compact table, one short row per subagent (11 rows visible, the rest scroll inside it): its task, type, running or done, its own context and tokens, calls and latest action. Nested subagents sit under the one that started them. Click a column to sort; click a row for its details card, and open any subagent's full breakdown from there
- **Session cloud** — every event in the session, sized by tokens, around a pulsing orange core. The core beats like a heart: calmly when the session is idle and faster while it works, with an extra beat on new events, and each beat sends pulses out along the lines. New events fly out from the centre. Nothing moves if your system is set to reduce motion
- **What eats context** — file reads, tool output, replies and more, side by side
- **Tokens over time** — how the context grew, call by call
- **Before you type** — the startup block that loads before your first message
- **Skills** — which skills were used
- **Ways to save** — suggestions ranked for this specific session

## Install

In Claude Code, run:

```
/plugin marketplace add melwin007-max/claude-token-map
/plugin install token-map@token-map-tools
```

Restart Claude Code. That's it — nothing else to install.

On first use, the plugin downloads a small program for your system (about 6 MB) from this repo's [releases](https://github.com/melwin007-max/claude-token-map/releases) and verifies it against the published checksum. If the download isn't possible and Node.js is installed, it runs on Node instead. If neither works, Claude offers to install Node.js for you.

> **Where to run it:** use Claude Code in a terminal or in VS Code on your computer. It does not work from inside the Claude desktop app's chat, which runs commands in its own sandbox and can't see your local sessions.

## Use

| Command | What it does |
|---|---|
| `/token-map` | Opens the dashboard at http://127.0.0.1:4321 (http://localhost:4321 works too) |
| `/token-map status` | Tells you whether it's running |
| `/token-map stop` | Stops it (it starts again with your next session) |
| `/token-map hub on` / `hub off` / `hub` | Collect usage from other computers on this one (see [Other computers and cloud sessions](#other-computers-and-cloud-sessions)) |
| `/token-map connect <address> <secret>` | Send this computer's usage to a hub |
| `/token-map disconnect` | Stop sending usage to the hub |

The dashboard starts automatically in the background whenever a Claude Code session starts.

### Which sessions appear

| Where you use Claude | Shown? | How |
|---|---|---|
| Claude Code in a terminal or VS Code on this computer | Yes, in full detail | From the session files in `~/.claude/projects` |
| Claude desktop app, Code tab | Expected, not yet confirmed | It runs Claude Code on this computer, which normally writes to the same folder |
| Claude desktop app, Cowork (on this computer) | Yes, in full detail (experimental) | From the desktop app's session folder; this location is undocumented and may change |
| Claude Code on another computer | Yes, numbers only, with hub mode | Claude Code's built-in telemetry, sent to your hub |
| Claude Code on the web (cloud sessions) | Yes, numbers only, with hub mode and a public https address | Same telemetry, set in the cloud environment |
| Chats in the Claude app or claude.ai, and Cowork running in the cloud | No | They don't run Claude Code on your computer. An organization admin can send Cowork telemetry to a hub |

Each card shows where the session runs: **Terminal**, **VS Code**, **Desktop app**, **Cowork**, **Remote** or **Cloud**.

### Other computers and cloud sessions

One computer is the **hub**; the others send their token usage to it.

1. On the hub computer, in Claude Code: `/token-map hub on`. It prints a line like `/token-map connect http://192.168.1.20:4321 <secret>`.
2. On each other computer (with this plugin installed), run that line in Claude Code, then restart Claude Code there.
3. Their sessions appear on the hub's dashboard, marked **Remote** with the computer's name.

What `connect` does: it adds a few settings to the `env` block of `~/.claude/settings.json` that turn on Claude Code's [built-in telemetry](https://code.claude.com/docs/en/monitoring-usage) for logs only, sent as OTLP JSON to the hub with the secret (`CLAUDE_CODE_ENABLE_TELEMETRY`, `OTEL_LOGS_EXPORTER`, `OTEL_EXPORTER_OTLP_LOGS_*`, and `host.name` in `OTEL_RESOURCE_ATTRIBUTES`). A backup of your original file is kept as `settings.json.token-map.bak`. `disconnect` removes exactly what `connect` added. If telemetry is already set up on that computer (for example by your company), `connect` refuses and changes nothing.

What the hub receives: for each model call, the token counts, model, session id, subagent id and the computer name. Prompts, replies, code and file contents are not sent (Claude Code redacts them by default, and `connect` keeps it that way). Remote sessions therefore show tokens, context size, calls, trend and subagents, but not the "What eats context" breakdown.

Security: the dashboard and its data stay private to the hub computer even in hub mode; other computers can only send usage, and only with the secret. Twenty wrong secrets from one address in ten minutes lock that address out for a while. Your firewall may ask to allow the token map: allow it on private networks only. The hub keeps remote sessions in memory: restarting it clears them.

Cloud sessions (Claude Code on the web): the hub needs a public **https** address (for example through Cloudflare Tunnel or Tailscale Funnel to port 4321). In the cloud environment's settings, set the same variables `connect` writes, with that https address, and allow its domain in the environment's network settings; then start a new cloud session. Cloud sessions show as **Cloud**.

## Supported systems

macOS, Linux and Windows, on Intel/AMD (x64) and ARM64. Any other system works through the Node.js fallback.

## Settings

Set these environment variables before starting Claude Code:

| Variable | Default | What it changes |
|---|---|---|
| `TOKEN_MAP_PORT` | `4321` | Port for the dashboard |
| `HOURS` | `24` | The time filter the page starts with (you can change it on the page; it is remembered) |
| `TOKEN_MAP_MAX_DAYS` | `30` | How far back sessions are loaded, for the "All" filter |
| `CLAUDE_CONFIG_DIR` | `~/.claude` | Where your Claude Code config lives, if not the default |
| `TOKEN_MAP_EXTRA_DIRS` | (none) | More folders with Claude Code session files, separated by `:` (`;` on Windows), for example a second config folder |
| `TOKEN_MAP_COWORK_DIR` | auto | Where the desktop app keeps Cowork sessions; `off` turns that off |
| `TOKEN_MAP_HUB`, `TOKEN_MAP_SECRET` | from `/token-map hub` | Turn hub mode on (`1`) or off (`0`) and set its secret, instead of the command |
| `TOKEN_MAP_BIND` | `127.0.0.1` (`0.0.0.0` in hub mode) | Network address to listen on |

## How the numbers work

- **Totals** come from the usage Claude Code records for each model call: input (including cache) plus output, with subagents included.
- **The split by kind** (file reads, tool output, replies…) is estimated at about 4 characters per token, then scaled so the parts add up to the measured context.
- **The context window** is picked per session: 1M when the model has a 1M window or the context has gone past 200k, otherwise 200k. The buttons under "Tokens over time" override it.
- **Subagents** each have their own transcript; their numbers come from the usage recorded in it. A subagent shows as *done* once Claude Code marks it finished, *running* while its transcript is still changing, and *idle* otherwise.
- For the exact breakdown of the startup block, run `/context` in Claude Code.

Claude Code's session file format is not a public interface and may change between versions, which can affect the numbers.

## Privacy

- Reads only your local Claude Code session files (`~/.claude/projects`, and the desktop app's Cowork folder if there is one)
- Serves the dashboard to this computer only: it listens on `127.0.0.1` and answers requests from this computer for `localhost` only
- Hub mode is off unless you turn it on. When it is on, other computers can only send usage numbers, with the secret; they can't see the dashboard
- The program itself goes online only once: the first-time download from this repo's releases
- The dashboard page loads its font from Google Fonts; no session data is included in that request

## Troubleshooting

| Problem | Fix |
|---|---|
| The dashboard won't open | Run `/token-map status`, then check the log at `~/.claude/token-map/watcher.log` |
| Port 4321 is already in use | Set `TOKEN_MAP_PORT` to another port and restart Claude Code |
| "needs Node.js" message | The program couldn't be downloaded; let Claude install Node.js (LTS), then run `/token-map` again |
| No sessions shown | Make sure you're running Claude Code on this computer (not in the desktop app's sandbox), or pick a longer time on the page (up to All) |

## Uninstall

```
/plugin uninstall token-map@token-map-tools
```

Then delete the `~/.claude/token-map` folder to remove the downloaded program and logs.

---

## For maintainers

### Releasing a new version

1. Set the same new version in `plugins/token-map/scripts/launch.sh` (`VERSION=`) and `plugins/token-map/.claude-plugin/plugin.json`.
2. Push to `main`.
3. The **Release** workflow builds the program for macOS, Linux and Windows (x64 and ARM64) and publishes release `v<version>` with `checksums.txt`. It skips versions that are already released, and stops with a clear error if the two version numbers differ or if `REPO` in `launch.sh` doesn't match this repository.

To build locally (needs Go 1.21+): `sh build.sh 0.4.1` → files appear in `dist/`.

### Repository layout

```
.claude-plugin/marketplace.json   marketplace that lists the plugin
plugins/token-map/                the plugin: command, startup hook, launcher, dashboard page, Node fallback
src/                              Go source of the program (the page is embedded at build time)
.github/workflows/release.yml     builds and publishes the program when the version changes
```

## License

[MIT](LICENSE) © 2026 melwin007-max
