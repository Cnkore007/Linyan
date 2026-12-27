#!/usr/bin/env bash
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel)"
cd "$repo_root"

chmod +x .githooks/pre-commit scripts/repo-guard.py scripts/setup-hooks.sh
git config core.hooksPath .githooks

echo "[setup-hooks] Configured core.hooksPath=.githooks and verified executable flags."
