# Token Map

**See where your Claude Code tokens go — live, on your own computer.**

A live dashboard of every Claude Code session on your machine: how full each context window is, what is filling it, each subagent in its own lane, up to 4 pinned sessions side by side, tokens over time, the startup block, skills used, and ranked ways to save. Runs locally on `127.0.0.1`; sends nothing anywhere unless you connect it to your own hub. Also shows the desktop app's Cowork sessions, and other computers' sessions through hub mode.

## Install

```
/plugin marketplace add melwin007-max/claude-token-map
/plugin install token-map@token-map-tools
```

Restart Claude Code. The first run downloads a small program for your system (about 6 MB) and verifies its checksum; if that isn't possible, it uses Node.js.

Run it from Claude Code in a terminal or VS Code on your computer — not from the Claude desktop app's chat, which runs in its own sandbox.

## Use

| Command | What it does |
|---|---|
| `/token-map` | Opens the dashboard at http://127.0.0.1:4321 (http://localhost:4321 works too) |
| `/token-map status` | Tells you whether it's running |
| `/token-map stop` | Stops it (it starts again with your next session) |
| `/token-map hub on` | Collect usage from your other computers here (prints the `connect` line for them) |
| `/token-map connect <address> <secret>` / `disconnect` | Send this computer's usage to a hub, or stop |

Settings: `TOKEN_MAP_PORT` (default 4321), `HOURS` (time filter the page starts with, default 24), `TOKEN_MAP_MAX_DAYS` (default 30), `CLAUDE_CONFIG_DIR` (default `~/.claude`).
Log: `~/.claude/token-map/watcher.log`

Full documentation: https://github.com/melwin007-max/claude-token-map
