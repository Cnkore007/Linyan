#!/usr/bin/env bash
# A/B upgrade, health-gated automatic rollback, and offline recovery manager
# for 灵衍 · Linyan standalone appliance (SP-09 / M4).
# Compatible with bash 3.2+ on macOS and Linux (including Alpine BusyBox userland).
set -euo pipefail
umask 077

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd -P)"
ROOT_DIR="/var/lib/linyan"

usage() {
  cat <<'EOF'
Usage: linyan-os-ctl.sh [--root <dir>] <command> [options]

Commands:
  init [--version <v>] [--listen-addr <addr>] [--allow-lan] [--seed-binary <path>]
      Initialize appliance directories, pairing code (0600), and state JSON.

  status
      Print current appliance slot, version, symlink target, and rollback status.

  upgrade --version <v> --binary <path> [--health-url <url>] [--health-timeout <sec>]
          [--health-retries <n>] [--expect-sha256 <hex>]
      Write pre-upgrade marker, stage binary into inactive slot (a/b), perform
      atomic symlink swap, probe health URL, and AUTOMATICALLY roll back on failure.

  rollback [--reason <text>]
      Manually swap current symlink back to the previous slot.

  restore-check --archive <path.linyan> [--passphrase <pass>] [--linyan-bin <path>]
      Perform read-only offline pre-flight check on a .linyan archive without
      modifying the live SQLite database.
EOF
}

is_safe_version() {
  case "$1" in
    ""|.*|*..*|*/*) return 1 ;;
  esac
  printf '%s' "$1" | grep -Eq '^[A-Za-z0-9._+-]+$'
}

sha256_file() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 -r "$file" | awk '{print $1}'
  else
    echo "error: no SHA-256 tool found (sha256sum, shasum, or openssl)" >&2
    return 1
  fi
}

file_size_bytes() {
  local file="$1"
  wc -c < "$file" | tr -d '[:space:]'
}

json_escape() {
  printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

json_get_string() {
  local file="$1"
  local key="$2"
  sed -En "s/^[[:space:]]*\"${key}\"[[:space:]]*:[[:space:]]*\"(.*)\"[[:space:]]*,?[[:space:]]*$/\1/p" "$file" | head -n 1
}

json_get_bool() {
  local file="$1"
  local key="$2"
  sed -En "s/^[[:space:]]*\"${key}\"[[:space:]]*:[[:space:]]*(true|false).*/\1/p" "$file" | head -n 1
}

state_file_path() {
  printf '%s/state/appliance-state.json' "$ROOT_DIR"
}

require_initialized() {
  local sf
  sf="$(state_file_path)"
  if [ ! -f "$sf" ]; then
    echo "error: appliance not initialized at ${ROOT_DIR} (missing ${sf})" >&2
    exit 1
  fi
  if [ "$(json_get_bool "$sf" "initialized")" != "true" ]; then
    echo "error: appliance state is not marked initialized: ${sf}" >&2
    exit 1
  fi
}

# Atomically replace the `current` symlink (pointing to a directory) with a new
# relative target (`slots/slot-a` or `slots/slot-b`).
atomic_swap_symlink() {
  local target_rel="$1"
  local link_path="${ROOT_DIR}/current"
  local tmp_link="${ROOT_DIR}/.current.tmp.$$"

  rm -f "$tmp_link"
  ln -s "$target_rel" "$tmp_link"

  if [ -L "$link_path" ] || [ ! -e "$link_path" ]; then
    case "$(uname -s)" in
      Darwin|*BSD*)
        mv -hf "$tmp_link" "$link_path"
        ;;
      *)
        mv -Tf "$tmp_link" "$link_path"
        ;;
    esac
  else
    rm -f "$tmp_link"
    echo "error: ${link_path} exists and is not a symlink; refusing unsafe overwrite" >&2
    return 1
  fi
}

probe_health() {
  local url="$1"
  local timeout_sec="$2"
  local retries="$3"
  local attempt=1

  while [ "$attempt" -le "$retries" ]; do
    if command -v curl >/dev/null 2>&1; then
      if curl -fsS --max-time "$timeout_sec" "$url" >/dev/null 2>&1; then
        return 0
      fi
    elif command -v wget >/dev/null 2>&1; then
      if wget -qO- -T "$timeout_sec" "$url" >/dev/null 2>&1; then
        return 0
      fi
    else
      echo "error: neither curl nor wget is available to probe health URL" >&2
      return 1
    fi
    attempt=$((attempt + 1))
    if [ "$attempt" -le "$retries" ]; then
      sleep 0.2 2>/dev/null || sleep 1
    fi
  done
  return 1
}

write_state() {
  local active_slot="$1"
  local previous_slot="$2"
  local current_version="$3"
  local previous_version="$4"
  local rollback_reason="$5"
  local rollback_at="$6"
  local sf device_id listen_addr allow_lan pairing_hash pairing_file created_at now_utc

  sf="$(state_file_path)"
  device_id="$(json_get_string "$sf" "device_id")"
  listen_addr="$(json_get_string "$sf" "listen_addr")"
  allow_lan="$(json_get_bool "$sf" "allow_lan")"
  [ -n "$allow_lan" ] || allow_lan="false"
  pairing_hash="$(json_get_string "$sf" "pairing_code_sha256")"
  pairing_file="$(json_get_string "$sf" "pairing_code_file")"
  created_at="$(json_get_string "$sf" "created_at")"
  now_utc="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"

  local tmp_state="${ROOT_DIR}/state/.appliance-state.json.tmp.$$"
  cat > "$tmp_state" <<EOF
{
  "initialized": true,
  "product": "Linyan",
  "device_id": "$(json_escape "$device_id")",
  "active_slot": "$(json_escape "$active_slot")",
  "previous_slot": "$(json_escape "$previous_slot")",
  "current_version": "$(json_escape "$current_version")",
  "previous_version": "$(json_escape "$previous_version")",
  "listen_addr": "$(json_escape "$listen_addr")",
  "allow_lan": ${allow_lan},
  "anonymous_public_access": false,
  "pairing_code_sha256": "$(json_escape "$pairing_hash")",
  "pairing_code_file": "$(json_escape "$pairing_file")",
  "root_dir": "$(json_escape "$ROOT_DIR")",
  "last_rollback_reason": "$(json_escape "$rollback_reason")",
  "last_rollback_at": "$(json_escape "$rollback_at")",
  "created_at": "$(json_escape "$created_at")",
  "updated_at": "${now_utc}"
}
EOF
  chmod 0600 "$tmp_state"
  mv -f "$tmp_state" "$sf"
}

cmd_init() {
  local fb="${SCRIPT_DIR}/first-boot.sh"
  if [ ! -x "$fb" ]; then
    echo "error: first-boot helper not executable: ${fb}" >&2
    exit 1
  fi
  "$fb" --root "$ROOT_DIR" "$@"
}

cmd_status() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --root)
        [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
        ROOT_DIR="$2"
        shift 2
        ;;
      -h|--help) usage; exit 0 ;;
      *) echo "error: unknown status option: $1" >&2; exit 1 ;;
    esac
  done

  require_initialized
  local sf current_target slot_a_ver slot_b_ver last_marker allow_lan_val
  sf="$(state_file_path)"
  current_target=""
  if [ -L "${ROOT_DIR}/current" ]; then
    current_target="$(readlink "${ROOT_DIR}/current")"
  fi
  slot_a_ver=""
  [ -f "${ROOT_DIR}/slots/slot-a/VERSION" ] && slot_a_ver="$(head -n 1 "${ROOT_DIR}/slots/slot-a/VERSION")"
  slot_b_ver=""
  [ -f "${ROOT_DIR}/slots/slot-b/VERSION" ] && slot_b_ver="$(head -n 1 "${ROOT_DIR}/slots/slot-b/VERSION")"
  last_marker=""
  if [ -d "${ROOT_DIR}/backups" ]; then
    last_marker="$(ls -1 "${ROOT_DIR}/backups"/pre-upgrade-*.marker 2>/dev/null | tail -n 1 || true)"
  fi
  allow_lan_val="$(json_get_bool "$sf" "allow_lan")"
  [ -n "$allow_lan_val" ] || allow_lan_val="false"

  cat <<EOF
{
  "root_dir": "$(json_escape "$ROOT_DIR")",
  "initialized": true,
  "active_slot": "$(json_escape "$(json_get_string "$sf" "active_slot")")",
  "previous_slot": "$(json_escape "$(json_get_string "$sf" "previous_slot")")",
  "current_version": "$(json_escape "$(json_get_string "$sf" "current_version")")",
  "previous_version": "$(json_escape "$(json_get_string "$sf" "previous_version")")",
  "current_target": "$(json_escape "$current_target")",
  "slot_a_version": "$(json_escape "$slot_a_ver")",
  "slot_b_version": "$(json_escape "$slot_b_ver")",
  "anonymous_public_access": false,
  "allow_lan": ${allow_lan_val},
  "last_rollback_reason": "$(json_escape "$(json_get_string "$sf" "last_rollback_reason")")",
  "last_rollback_at": "$(json_escape "$(json_get_string "$sf" "last_rollback_at")")",
  "last_marker": "$(json_escape "$last_marker")"
}
EOF
}

cmd_upgrade() {
  local version=""
  local binary=""
  local health_url=""
  local health_timeout="3"
  local health_retries="3"
  local expect_sha=""

  while [ $# -gt 0 ]; do
    case "$1" in
      --root)
        [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
        ROOT_DIR="$2"
        shift 2
        ;;
      --version)
        [ $# -ge 2 ] || { echo "error: --version requires a value" >&2; exit 1; }
        version="$2"
        shift 2
        ;;
      --binary)
        [ $# -ge 2 ] || { echo "error: --binary requires a file path" >&2; exit 1; }
        binary="$2"
        shift 2
        ;;
      --health-url)
        [ $# -ge 2 ] || { echo "error: --health-url requires a URL" >&2; exit 1; }
        health_url="$2"
        shift 2
        ;;
      --health-timeout)
        [ $# -ge 2 ] || { echo "error: --health-timeout requires seconds" >&2; exit 1; }
        health_timeout="$2"
        shift 2
        ;;
      --health-retries)
        [ $# -ge 2 ] || { echo "error: --health-retries requires a count" >&2; exit 1; }
        health_retries="$2"
        shift 2
        ;;
      --expect-sha256)
        [ $# -ge 2 ] || { echo "error: --expect-sha256 requires a hex digest" >&2; exit 1; }
        expect_sha="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')"
        shift 2
        ;;
      -h|--help) usage; exit 0 ;;
      *) echo "error: unknown upgrade option: $1" >&2; exit 1 ;;
    esac
  done

  require_initialized

  if [ -z "$version" ] || ! is_safe_version "$version"; then
    echo "error: upgrade requires a valid --version (alphanumeric, . _ + -)" >&2
    exit 1
  fi
  if [ -z "$binary" ] || [ ! -f "$binary" ] || [ ! -r "$binary" ] || [ ! -s "$binary" ]; then
    echo "error: upgrade requires an existing, readable, non-empty --binary file" >&2
    exit 1
  fi
  if ! printf '%s' "$health_timeout" | grep -Eq '^[0-9]+$' || [ "$health_timeout" -le 0 ]; then
    echo "error: --health-timeout must be a positive integer" >&2
    exit 1
  fi
  if ! printf '%s' "$health_retries" | grep -Eq '^[0-9]+$' || [ "$health_retries" -le 0 ]; then
    echo "error: --health-retries must be a positive integer" >&2
    exit 1
  fi

  local actual_sha
  actual_sha="$(sha256_file "$binary" | tr '[:upper:]' '[:lower:]')"
  if [ -n "$expect_sha" ]; then
    if ! printf '%s' "$expect_sha" | grep -Eq '^[0-9a-f]{64}$'; then
      echo "error: --expect-sha256 must be a 64-character hex digest" >&2
      exit 1
    fi
    if [ "$actual_sha" != "$expect_sha" ]; then
      echo "error: SHA-256 mismatch (expected=${expect_sha}, actual=${actual_sha}); aborting before staging" >&2
      exit 1
    fi
  fi

  local sf prev_slot prev_ver prev_prev_slot prev_prev_ver target_slot
  sf="$(state_file_path)"
  prev_slot="$(json_get_string "$sf" "active_slot")"
  prev_ver="$(json_get_string "$sf" "current_version")"
  prev_prev_slot="$(json_get_string "$sf" "previous_slot")"
  prev_prev_ver="$(json_get_string "$sf" "previous_version")"
  if [ "$prev_slot" != "a" ] && [ "$prev_slot" != "b" ]; then
    echo "error: invalid active_slot '${prev_slot}' in ${sf}" >&2
    exit 1
  fi
  if [ "$prev_slot" = "a" ]; then
    target_slot="b"
  else
    target_slot="a"
  fi

  local ts marker_file target_dir slot_backup_dir
  ts="$(date -u '+%Y%m%dT%H%M%SZ')"
  mkdir -p "${ROOT_DIR}/backups" "${ROOT_DIR}/slots/slot-${target_slot}"
  chmod 0700 "${ROOT_DIR}/backups"

  # Write pre-upgrade marker BEFORE mutating any slot or symlink.
  marker_file="${ROOT_DIR}/backups/pre-upgrade-${ts}-${prev_ver:-unknown}-to-${version}.marker"
  cat > "$marker_file" <<EOF
timestamp=${ts}
previous_slot=${prev_slot}
previous_version=${prev_ver}
target_slot=${target_slot}
target_version=${version}
binary_sha256=${actual_sha}
health_url=${health_url}
result=in_progress
EOF
  chmod 0600 "$marker_file"

  # Snapshot the inactive slot so a failed health check can restore it cleanly
  # without ever leaving a broken binary in the rollback slot.
  target_dir="${ROOT_DIR}/slots/slot-${target_slot}"
  slot_backup_dir="${ROOT_DIR}/backups/.slot-${target_slot}-backup.$$"
  rm -rf "$slot_backup_dir"
  mkdir -p "$slot_backup_dir"
  for f in linyan-daemon VERSION SHA256; do
    if [ -e "${target_dir}/${f}" ]; then
      cp -p "${target_dir}/${f}" "${slot_backup_dir}/${f}"
    fi
  done

  # Stage binary into inactive slot.
  cp "$binary" "${target_dir}/linyan-daemon.tmp.$$"
  chmod 0755 "${target_dir}/linyan-daemon.tmp.$$"
  mv -f "${target_dir}/linyan-daemon.tmp.$$" "${target_dir}/linyan-daemon"
  printf '%s\n' "$version" > "${target_dir}/VERSION"
  printf '%s\n' "$actual_sha" > "${target_dir}/SHA256"

  # Atomic symlink swap to target slot.
  atomic_swap_symlink "slots/slot-${target_slot}"

  # Health check gate; automatically roll back on failure and restore inactive slot.
  if [ -n "$health_url" ]; then
    if ! probe_health "$health_url" "$health_timeout" "$health_retries"; then
      local reason now_utc
      reason="health check failed for ${health_url} after swapping to slot-${target_slot} (${version})"
      now_utc="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
      atomic_swap_symlink "slots/slot-${prev_slot}"
      for f in linyan-daemon VERSION SHA256; do
        if [ -e "${slot_backup_dir}/${f}" ]; then
          mv -f "${slot_backup_dir}/${f}" "${target_dir}/${f}"
        else
          rm -f "${target_dir}/${f}"
        fi
      done
      rm -rf "$slot_backup_dir"
      write_state "$prev_slot" "$prev_prev_slot" "$prev_ver" "$prev_prev_ver" "$reason" "$now_utc"
      printf 'result=rolled_back\nrollback_reason=%s\nrollback_at=%s\n' "$reason" "$now_utc" >> "$marker_file"
      echo "error: ${reason}; automatically rolled back to slot-${prev_slot} (${prev_ver})" >&2
      exit 2
    fi
  fi

  rm -rf "$slot_backup_dir"
  write_state "$target_slot" "$prev_slot" "$version" "$prev_ver" "" ""
  printf 'result=committed\n' >> "$marker_file"
  echo "upgrade: committed slot-${target_slot} (version=${version}, previous_slot=${prev_slot}, marker=${marker_file})"
}

cmd_rollback() {
  local reason="manual rollback"
  while [ $# -gt 0 ]; do
    case "$1" in
      --root)
        [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
        ROOT_DIR="$2"
        shift 2
        ;;
      --reason)
        [ $# -ge 2 ] || { echo "error: --reason requires text" >&2; exit 1; }
        reason="$2"
        shift 2
        ;;
      -h|--help) usage; exit 0 ;;
      *) echo "error: unknown rollback option: $1" >&2; exit 1 ;;
    esac
  done

  require_initialized
  local sf active_slot prev_slot cur_ver prev_ver now_utc
  sf="$(state_file_path)"
  active_slot="$(json_get_string "$sf" "active_slot")"
  prev_slot="$(json_get_string "$sf" "previous_slot")"
  cur_ver="$(json_get_string "$sf" "current_version")"
  prev_ver="$(json_get_string "$sf" "previous_version")"

  if [ -z "$prev_slot" ] || { [ "$prev_slot" != "a" ] && [ "$prev_slot" != "b" ]; }; then
    echo "error: no valid previous_slot recorded for rollback" >&2
    exit 1
  fi
  if [ "$prev_slot" = "$active_slot" ]; then
    echo "error: previous_slot equals active_slot (${active_slot}); nothing to roll back" >&2
    exit 1
  fi
  if [ ! -d "${ROOT_DIR}/slots/slot-${prev_slot}" ]; then
    echo "error: rollback target directory missing: ${ROOT_DIR}/slots/slot-${prev_slot}" >&2
    exit 1
  fi

  now_utc="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  atomic_swap_symlink "slots/slot-${prev_slot}"
  write_state "$prev_slot" "$active_slot" "$prev_ver" "$cur_ver" "$reason" "$now_utc"
  echo "rollback: swapped current to slot-${prev_slot} (version=${prev_ver}, reason=${reason})"
}

cmd_restore_check() {
  local archive=""
  local passphrase=""
  local linyan_bin=""

  while [ $# -gt 0 ]; do
    case "$1" in
      --root)
        [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
        ROOT_DIR="$2"
        shift 2
        ;;
      --archive)
        [ $# -ge 2 ] || { echo "error: --archive requires a .linyan path" >&2; exit 1; }
        archive="$2"
        shift 2
        ;;
      --passphrase)
        [ $# -ge 2 ] || { echo "error: --passphrase requires a value" >&2; exit 1; }
        passphrase="$2"
        shift 2
        ;;
      --linyan-bin)
        [ $# -ge 2 ] || { echo "error: --linyan-bin requires a path" >&2; exit 1; }
        linyan_bin="$2"
        shift 2
        ;;
      -h|--help) usage; exit 0 ;;
      *) echo "error: unknown restore-check option: $1" >&2; exit 1 ;;
    esac
  done

  if [ -z "$archive" ]; then
    echo "error: restore-check requires --archive <path.linyan>" >&2
    exit 1
  fi
  case "$archive" in
    *.linyan) ;;
    *)
      echo "error: archive must have .linyan extension: ${archive}" >&2
      exit 1
      ;;
  esac
  if [ ! -f "$archive" ] || [ ! -r "$archive" ] || [ ! -s "$archive" ]; then
    echo "error: archive does not exist, is unreadable, or is empty: ${archive}" >&2
    exit 1
  fi

  local size_bytes archive_sha cli_status="skipped_cli_not_found"
  size_bytes="$(file_size_bytes "$archive")"
  archive_sha="$(sha256_file "$archive")"

  if [ -z "$linyan_bin" ]; then
    if [ -x "${ROOT_DIR}/current/linyan" ]; then
      linyan_bin="${ROOT_DIR}/current/linyan"
    elif [ -x "/usr/local/bin/linyan" ]; then
      linyan_bin="/usr/local/bin/linyan"
    elif command -v linyan >/dev/null 2>&1; then
      linyan_bin="$(command -v linyan)"
    fi
  fi

  if [ -n "$linyan_bin" ]; then
    if [ ! -x "$linyan_bin" ]; then
      echo "error: --linyan-bin is not executable: ${linyan_bin}" >&2
      exit 1
    fi
    if [ -n "$passphrase" ]; then
      if ! "$linyan_bin" legacy inspect --file "$archive" --passphrase "$passphrase" >/dev/null; then
        echo "error: offline legacy inspect failed for ${archive}" >&2
        exit 1
      fi
    else
      if ! "$linyan_bin" legacy inspect --file "$archive" >/dev/null; then
        echo "error: offline legacy inspect failed for ${archive}" >&2
        exit 1
      fi
    fi
    cli_status="verified_by_linyan_cli"
  fi

  cat <<EOF
{
  "archive": "$(json_escape "$archive")",
  "size_bytes": ${size_bytes},
  "sha256": "${archive_sha}",
  "read_only": true,
  "live_db_modified": false,
  "cli_inspect": "${cli_status}"
}
EOF
}

# Parse optional global --root before command.
while [ $# -gt 0 ]; do
  case "$1" in
    --root)
      [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
      ROOT_DIR="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      break
      ;;
  esac
done

if [ $# -eq 0 ]; then
  usage >&2
  exit 1
fi

COMMAND="$1"
shift

case "$COMMAND" in
  init) cmd_init "$@" ;;
  status) cmd_status "$@" ;;
  upgrade) cmd_upgrade "$@" ;;
  rollback) cmd_rollback "$@" ;;
  restore-check) cmd_restore_check "$@" ;;
  *)
    echo "error: unknown command: ${COMMAND}" >&2
    usage >&2
    exit 1
    ;;
esac
