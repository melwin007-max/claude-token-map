# Token Map for Claude Code

**See where your Claude Code tokens go — live, on your own computer.**

Token Map is a Claude Code plugin that watches every Claude Code session on your machine and turns it into a live dashboard in your browser. It shows how full each session's context window is, what is filling it, and what you can do to use fewer tokens.

Everything stays local: the dashboard listens on `127.0.0.1` only and sends nothing anywhere.

---

## What you get

**All sessions at a glance**
- A card for every active session: tokens in context right now, how full the context window is (200k or 1M, picked per session), the trend, number of model calls and subagents (and how many are running)
- Tokens processed and output tokens for today, across all sessions
- **Pinned sessions** — pin up to 4 sessions to watch them side by side, each updating live with its context, trend, top context eaters and subagents

**Deep dive into one session**
- **Subagents** — one lane per subagent: what it was asked to do, its own context and tokens, its latest actions (files read, commands run), and whether it is running or done. Nested subagents sit under the one that started them. Open any lane to see that subagent's full breakdown
- **Session cloud** — every event in the session, sized by tokens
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
| `/token-map` | Opens the dashboard at http://localhost:4321 |
| `/token-map status` | Tells you whether it's running |
| `/token-map stop` | Stops it (it starts again with your next session) |

The dashboard starts automatically in the background whenever a Claude Code session starts.

## Supported systems

macOS, Linux and Windows, on Intel/AMD (x64) and ARM64. Any other system works through the Node.js fallback.

## Settings

Set these environment variables before starting Claude Code:

| Variable | Default | What it changes |
|---|---|---|
| `TOKEN_MAP_PORT` | `4321` | Port for the dashboard |
| `HOURS` | `24` | How far back to show sessions |
| `CLAUDE_CONFIG_DIR` | `~/.claude` | Where your Claude Code config lives, if not the default |

## How the numbers work

- **Totals** come from the usage Claude Code records for each model call: input (including cache) plus output, with subagents included.
- **The split by kind** (file reads, tool output, replies…) is estimated at about 4 characters per token, then scaled so the parts add up to the measured context.
- **The context window** is picked per session: 1M when the model has a 1M window or the context has gone past 200k, otherwise 200k. The buttons under "Tokens over time" override it.
- **Subagents** each have their own transcript; their numbers come from the usage recorded in it. A subagent shows as *done* once Claude Code marks it finished, *running* while its transcript is still changing, and *idle* otherwise.
- For the exact breakdown of the startup block, run `/context` in Claude Code.

Claude Code's session file format is not a public interface and may change between versions, which can affect the numbers.

## Privacy

- Reads only your local Claude Code session files (`~/.claude/projects`)
- Serves the dashboard on `127.0.0.1` only and accepts requests for `localhost` only
- The program itself goes online only once: the first-time download from this repo's releases
- The dashboard page loads its font from Google Fonts; no session data is included in that request

## Troubleshooting

| Problem | Fix |
|---|---|
| The dashboard won't open | Run `/token-map status`, then check the log at `~/.claude/token-map/watcher.log` |
| Port 4321 is already in use | Set `TOKEN_MAP_PORT` to another port and restart Claude Code |
| "needs Node.js" message | The program couldn't be downloaded; let Claude install Node.js (LTS), then run `/token-map` again |
| No sessions shown | Make sure you're running Claude Code on this computer (not in the desktop app's sandbox), or raise `HOURS` |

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

To build locally (needs Go 1.21+): `sh build.sh 0.2.2` → files appear in `dist/`.

### Repository layout

```
.claude-plugin/marketplace.json   marketplace that lists the plugin
plugins/token-map/                the plugin: command, startup hook, launcher, dashboard page, Node fallback
src/                              Go source of the program (the page is embedded at build time)
.github/workflows/release.yml     builds and publishes the program when the version changes
```

## License

[MIT](LICENSE) © 2026 melwin007-max
