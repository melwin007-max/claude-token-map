# Token Map for Claude Code

A live dashboard of where your Claude Code tokens go. It watches every session on your computer and shows, in your browser:

- every active session as a card: tokens in context now, how full the window is, trend, calls, subagents
- tokens processed and output tokens today, across all sessions
- for the session you pick: a cloud of every event, what eats the context, tokens over time, the startup block, skills used, and ranked ways to save

Everything runs on your own computer. The program listens on `127.0.0.1` only and sends nothing anywhere.

## Install

In Claude Code:

```
/plugin marketplace add wizard-art007/claude-token-map
/plugin install token-map@token-map-tools
```

Restart Claude Code, then type `/token-map` in Claude Code running in a terminal (or VS Code) on your computer. It watches Claude Code sessions, so it does not work from inside the Claude desktop app's chat, which runs commands in its own sandbox. Nothing else to install: the first run downloads a small program for your computer (about 6 MB) from this repo's releases and checks it against its published checksum. If the download isn't possible and Node.js is installed, it uses Node instead; if neither works, Claude offers to install Node for you.

## Use

| Command | What it does |
|---|---|
| `/token-map` | Opens http://localhost:4321 in your browser |
| `/token-map status` | Says whether it is running |
| `/token-map stop` | Stops it (it starts again with your next session) |

## Settings (environment variables)

- `TOKEN_MAP_PORT`: port for the dashboard (default 4321)
- `HOURS`: how far back to show sessions (default 24)
- `CLAUDE_CONFIG_DIR`: if your Claude Code config is not in `~/.claude`

Logs: `~/.claude/token-map/watcher.log`

## How the numbers work

Totals come from the usage Claude Code records for each model call (input including cache, plus output; subagents included). The split by kind (file reads, tool output, replies…) is estimated at about 4 characters per token. For the exact split of the startup block, run `/context` in Claude Code. Claude Code's session file format is not a public interface and may change between versions.

## Releasing a new version (maintainers)

1. Set the same new version in `plugins/token-map/scripts/launch.sh` (`VERSION=`) and `plugins/token-map/.claude-plugin/plugin.json`.
2. Push to `main`.
3. The Release workflow builds the program for macOS, Linux and Windows (Intel and ARM) and publishes release `v<version>` with `checksums.txt`. It skips versions already released, and fails with a clear message if the two versions or the repo name in `launch.sh` don't match.

To build locally (needs Go 1.21+): `sh build.sh 0.2.0` → files in `dist/`.

## Layout

```
.claude-plugin/marketplace.json   marketplace that lists the plugin
plugins/token-map/                the plugin (command, hook, launcher, page, Node fallback)
src/                              Go source of the program (the page is embedded at build time)
.github/workflows/release.yml     builds and publishes the program when the version changes
```
