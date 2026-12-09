---
description: Open the live token map in your browser (or "stop", "status", "hub on|off", "connect <address> <secret>", "disconnect")
argument-hint: "[stop|status|hub on|hub off|connect <address> <secret>|disconnect]"
allowed-tools: Bash(sh:*)
---
!`sh "${CLAUDE_PLUGIN_ROOT}/scripts/launch.sh" $ARGUMENTS`

Report the result above to the user in one or two short sentences, then stop. If the result contains a `/token-map connect …` line, repeat that line exactly, because the user needs to copy it to their other computers. Don't repeat the secret anywhere else.

If you are running inside a sandbox or virtual machine rather than directly on the user's computer (for example the Claude desktop app's own workspace), tell the user plainly that the dashboard can't be opened from their browser here: the token map watches Claude Code sessions on their computer, so they should run /token-map in Claude Code in a terminal on that computer instead.

Only if the result contains TOKEN_MAP_NEEDS_SETUP: explain in plain words that the token map could not download its program and needs Node.js instead. Offer to install Node.js (LTS) for them using the usual installer for their system (winget on Windows, Homebrew on macOS, the package manager on Linux), and wait for their yes before running anything. After installing, run /token-map again.
