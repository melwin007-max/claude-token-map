---
description: Open the live token map in your browser (or "stop" / "status")
argument-hint: "[stop|status]"
allowed-tools: Bash(sh:*)
---
!`sh "${CLAUDE_PLUGIN_ROOT}/scripts/launch.sh" $ARGUMENTS`

Report the result above to the user in one short sentence, then stop.

Only if the result contains TOKEN_MAP_NEEDS_SETUP: explain in plain words that the token map could not download its program and needs Node.js instead. Offer to install Node.js (LTS) for them using the usual installer for their system (winget on Windows, Homebrew on macOS, the package manager on Linux), and wait for their yes before running anything. After installing, run /token-map again.
