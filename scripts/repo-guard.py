#!/usr/bin/env python3
"""Repository upload hygiene guard for Linyan.

Enforces that only source code, CI/CD configuration, and public documentation
enter Git history—blocking secrets, agent configs, design drafts, runtime
databases, local models, large binaries, and broken root Markdown links.
"""

from __future__ import annotations

import argparse
import fnmatch
import os
import posixpath
import re
import subprocess
import sys
from pathlib import PurePosixPath
from urllib.parse import unquote

MAX_FILE_BYTES = 2 * 1024 * 1024  # 2 MiB

FORBIDDEN_PREFIXES = (
    ".agents/",
    ".agent/",
    "_agents/",
    "_agent/",
    ".claude/",
    ".codex/",
    ".cursor/",
    ".windsurf/",
    ".cline/",
    ".roo/",
    ".copilot/",
    ".gemini/",
    ".antigravity/",
    ".mirasim/",
    "docs/",
    "handbook/",
    "manuals/",
    "specs/",
    "plans/",
    "rfc/",
    "rfcs/",
    "design/",
    "designs/",
    "prototypes/",
    "mockups/",
    "wireframes/",
    "build/",
    "dist/",
    "target/",
    "node_modules/",
    ".venv/",
    "venv/",
    "__pycache__/",
)

FORBIDDEN_FILENAMES = {
    "AGENTS.md",
    "CLAUDE.md",
    "GEMINI.md",
    "CODEX.md",
    ".cursorrules",
    ".windsurfrules",
    ".clinerules",
    ".DS_Store",
    "Thumbs.db",
    ".env",
}

ALLOWED_ENV_FILES = {".env.example", ".env.template"}

FORBIDDEN_EXTENSIONS = {
    ".pem",
    ".key",
    ".p12",
    ".pfx",
    ".jks",
    ".keystore",
    ".sqlite",
    ".sqlite3",
    ".db",
    ".sqlite-wal",
    ".sqlite-shm",
    ".sqlite3-wal",
    ".sqlite3-shm",
    ".db-wal",
    ".db-shm",
    ".fig",
    ".sketch",
    ".xd",
    ".psd",
    ".ai",
    ".afdesign",
    ".excalidraw",
    ".drawio",
    ".cnkore",
    ".linyan",
    ".gguf",
    ".safetensors",
    ".onnx",
    ".pt",
    ".pth",
    ".ckpt",
    ".mlmodel",
    ".mlx",
    ".zip",
    ".tar",
    ".gz",
    ".tgz",
    ".7z",
    ".rar",
    ".dmg",
    ".pkg",
    ".exe",
    ".msi",
    ".deb",
    ".rpm",
    ".appimage",
    ".log",
}

# Build patterns via concatenation so this script does not match itself.
SECRET_PATTERNS = [
    ("PEM private key header", re.compile("-----BEGIN " + r"(?:[A-Z0-9 ]+ )?PRIVATE KEY-----")),
    ("GitHub token", re.compile(r"\b(?:gh" + r"[pousr]_[A-Za-z0-9]{20,}|github_" + r"pat_[A-Za-z0-9_]{20,})\b")),
    ("AWS access key ID", re.compile(r"\bAK" + r"IA[0-9A-Z]{16}\b")),
    ("OpenAI/Anthropic API key", re.compile(r"\bsk-" + r"(?:proj-|ant-)[A-Za-z0-9_-]{16,}\b")),
    ("Google API key", re.compile(r"\bAI" + r"za[0-9A-Za-z_-]{35}\b")),
    ("Slack token", re.compile(r"\bxo" + r"x[baprs]-[A-Za-z0-9-]{10,}\b")),
]

SELF_PATH = "scripts/repo-guard.py"
MD_LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
INLINE_CODE_RE = re.compile(r"`[^`]*`")
FENCE_RE = re.compile(r"^\s*(?:```|~~~)")


def git_bytes(*args: str) -> bytes:
    proc = subprocess.run(
        ["git", *args],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    return proc.stdout


def list_files(mode: str) -> list[str]:
    if mode == "staged":
        raw = git_bytes("diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
    else:
        raw = git_bytes("ls-files", "-z")
    return [p.decode("utf-8", errors="surrogateescape") for p in raw.split(b"\0") if p]


def read_file_bytes(rel_path: str, mode: str) -> bytes | None:
    if mode == "staged":
        return git_bytes("show", f":{rel_path}")
    if not os.path.isfile(rel_path):
        return None
    with open(rel_path, "rb") as fh:
        return fh.read()


def check_path_rules(rel_path: str) -> list[str]:
    issues: list[str] = []
    norm = rel_path.replace("\\", "/")
    lower_norm = norm.lower()
    pure = PurePosixPath(norm)
    name = pure.name
    lower_name = name.lower()

    for prefix in FORBIDDEN_PREFIXES:
        p = prefix.lower()
        if lower_norm.startswith(p) or f"/{p}" in lower_norm:
            issues.append(f"{rel_path}: forbidden directory prefix '{prefix}'")
            break

    if name in FORBIDDEN_FILENAMES or lower_name in {f.lower() for f in FORBIDDEN_FILENAMES}:
        issues.append(f"{rel_path}: forbidden filename '{name}'")

    if lower_name.startswith(".env.") and lower_name not in ALLOWED_ENV_FILES:
        issues.append(f"{rel_path}: forbidden env file '{name}'")

    if "cnkore" in lower_name:
        issues.append(f"{rel_path}: forbidden legacy codename in filename")

    for pattern in ("*design*.md", "*handbook*.md", "*manual*.md", "*spec*.md"):
        if fnmatch.fnmatch(lower_name, pattern):
            issues.append(f"{rel_path}: forbidden internal documentation filename ({pattern})")
            break

    suffix = pure.suffix.lower()
    if suffix in FORBIDDEN_EXTENSIONS:
        issues.append(f"{rel_path}: forbidden extension '{suffix}'")

    if lower_norm.endswith(".tar.gz"):
        issues.append(f"{rel_path}: forbidden archive '.tar.gz'")

    return issues


def check_content_rules(rel_path: str, data: bytes) -> list[str]:
    issues: list[str] = []
    size = len(data)
    if size > MAX_FILE_BYTES:
        issues.append(f"{rel_path}: exceeds max file size ({size} > {MAX_FILE_BYTES} bytes)")

    if rel_path == SELF_PATH:
        return issues

    # Skip binary files containing NUL bytes.
    if b"\x00" in data[:8192]:
        return issues

    try:
        text = data.decode("utf-8")
    except UnicodeDecodeError:
        return issues

    for label, pattern in SECRET_PATTERNS:
        if pattern.search(text):
            issues.append(f"{rel_path}: potential secret detected ({label})")

    return issues


def check_root_markdown_links(tracked_files: list[str]) -> list[str]:
    issues: list[str] = []
    tracked_set = {p.replace("\\", "/") for p in tracked_files}

    for rel_path in tracked_files:
        norm = rel_path.replace("\\", "/")
        if "/" in norm or not norm.lower().endswith(".md"):
            continue
        if not os.path.isfile(norm):
            continue
        with open(norm, "r", encoding="utf-8", errors="replace") as fh:
            lines = fh.readlines()

        in_fence = False
        for lineno, line in enumerate(lines, start=1):
            if FENCE_RE.match(line):
                in_fence = not in_fence
                continue
            if in_fence:
                continue

            cleaned = INLINE_CODE_RE.sub("", line)
            for match in MD_LINK_RE.finditer(cleaned):
                raw_target = match.group(1).strip()
                if not raw_target:
                    continue
                if raw_target.startswith("<") and raw_target.endswith(">"):
                    raw_target = raw_target[1:-1].strip()
                # Strip optional title after whitespace.
                target = raw_target.split()[0].strip()
                lower_target = target.lower()
                if lower_target.startswith(("http://", "https://", "mailto:", "#")):
                    continue
                path_part = unquote(target.split("#", 1)[0].split("?", 1)[0])
                if not path_part:
                    continue
                cleaned_path = re.sub(r"^(?:\./)+", "", path_part)
                resolved = posixpath.normpath(cleaned_path)
                if resolved.startswith("../"):
                    issues.append(f"{norm}:{lineno}: link escapes repository root -> '{target}'")
                    continue
                if resolved not in tracked_set:
                    # Allow links to a tracked directory prefix (e.g., ".github/workflows/")
                    dir_prefix = resolved.rstrip("/") + "/"
                    if not any(p.startswith(dir_prefix) for p in tracked_set):
                        issues.append(f"{norm}:{lineno}: broken or untracked relative link -> '{target}'")

    return issues


def main() -> int:
    parser = argparse.ArgumentParser(description="Validate repository upload hygiene.")
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--staged", action="store_true", help="Check staged files (pre-commit).")
    group.add_argument("--all", action="store_true", help="Check all tracked files and root Markdown links.")
    args = parser.parse_args()

    mode = "staged" if args.staged else "all"
    files = list_files(mode)
    issues: list[str] = []

    for rel_path in files:
        issues.extend(check_path_rules(rel_path))
        data = read_file_bytes(rel_path, mode)
        if data is not None:
            issues.extend(check_content_rules(rel_path, data))

    if mode == "all":
        issues.extend(check_root_markdown_links(files))

    if issues:
        print(f"[repo-guard] FAILED ({len(issues)} issue(s) across {len(files)} file(s)):", file=sys.stderr)
        for item in issues:
            print(f"  - {item}", file=sys.stderr)
        return 1

    print(f"[repo-guard] OK ({len(files)} file(s) checked, mode={mode})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
