#!/usr/bin/env bash
# Idempotent first-boot initialization helper for 灵衍 · Linyan standalone appliance.
# Compatible with bash 3.2+ on macOS and Linux (including Alpine BusyBox userland).
set -euo pipefail
umask 077

ROOT_DIR="/var/lib/linyan"
APP_VERSION="0.1.0"
LISTEN_ADDR="127.0.0.1:41930"
ALLOW_LAN="false"
SEED_BINARY=""

usage() {
  cat <<'EOF'
Usage: first-boot.sh [options]

Options:
  --root <dir>          Appliance root directory (default: /var/lib/linyan)
  --version <ver>       Initial slot-a version label (default: 0.1.0)
  --listen-addr <addr>  Daemon listen address (default: 127.0.0.1:41930)
  --allow-lan           Explicitly allow non-loopback LAN bind with pairing auth
  --seed-binary <path>  Optional daemon binary copied to slot-a on first boot
  -h, --help            Show this help message
EOF
}

is_safe_version() {
  case "$1" in
    ""|.*|*..*|*/*) return 1 ;;
  esac
  printf '%s' "$1" | grep -Eq '^[A-Za-z0-9._+-]+$'
}

is_loopback_addr() {
  local addr="$1"
  local host="$addr"
  case "$addr" in
    \[*\]:*)
      host="${addr#\[}"
      host="${host%%\]:*}"
      ;;
    \[*\])
      host="${addr#\[}"
      host="${host%\]}"
      ;;
    *:*)
      host="${addr%:*}"
      ;;
  esac
  host="$(printf '%s' "$host" | tr '[:upper:]' '[:lower:]')"
  case "$host" in
    127.*|localhost|::1) return 0 ;;
    *) return 1 ;;
  esac
}

csprng_hex() {
  local bytes="$1"
  local out=""
  if [ -r /dev/urandom ] && command -v od >/dev/null 2>&1; then
    out="$(od -An -tx1 -N"$bytes" /dev/urandom | tr -d ' \t\r\n')"
  fi
  if [ "${#out}" -ne $((bytes * 2)) ] && command -v openssl >/dev/null 2>&1; then
    out="$(openssl rand -hex "$bytes" | tr -d ' \t\r\n')"
  fi
  if [ "${#out}" -ne $((bytes * 2)) ]; then
    echo "error: unable to generate ${bytes} bytes of CSPRNG entropy" >&2
    return 1
  fi
  printf '%s' "$out"
}

sha256_string() {
  local value="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    printf '%s' "$value" | sha256sum | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    printf '%s' "$value" | shasum -a 256 | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    printf '%s' "$value" | openssl dgst -sha256 -r | awk '{print $1}'
  else
    echo "error: no SHA-256 tool found (sha256sum, shasum, or openssl)" >&2
    return 1
  fi
}

json_escape() {
  printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

json_get_bool() {
  local file="$1"
  local key="$2"
  sed -En "s/^[[:space:]]*\"${key}\"[[:space:]]*:[[:space:]]*(true|false).*/\1/p" "$file" | head -n 1
}

while [ $# -gt 0 ]; do
  case "$1" in
    --root)
      [ $# -ge 2 ] || { echo "error: --root requires a path" >&2; exit 1; }
      ROOT_DIR="$2"
      shift 2
      ;;
    --version)
      [ $# -ge 2 ] || { echo "error: --version requires a value" >&2; exit 1; }
      APP_VERSION="$2"
      shift 2
      ;;
    --listen-addr)
      [ $# -ge 2 ] || { echo "error: --listen-addr requires host:port" >&2; exit 1; }
      LISTEN_ADDR="$2"
      shift 2
      ;;
    --allow-lan)
      ALLOW_LAN="true"
      shift
      ;;
    --seed-binary)
      [ $# -ge 2 ] || { echo "error: --seed-binary requires a path" >&2; exit 1; }
      SEED_BINARY="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [ -z "$ROOT_DIR" ]; then
  echo "error: --root must not be empty" >&2
  exit 1
fi

if ! is_safe_version "$APP_VERSION"; then
  echo "error: invalid --version value: $APP_VERSION" >&2
  exit 1
fi

# Never allow non-loopback anonymous public exposure.
if ! is_loopback_addr "$LISTEN_ADDR" && [ "$ALLOW_LAN" != "true" ]; then
  echo "error: refusing non-loopback listen address '$LISTEN_ADDR' without --allow-lan (anonymous public access is forbidden)" >&2
  exit 1
fi

if [ -n "$SEED_BINARY" ] && [ ! -f "$SEED_BINARY" ]; then
  echo "error: seed binary not found: $SEED_BINARY" >&2
  exit 1
fi

DATA_DIR="${ROOT_DIR}/data"
SLOTS_DIR="${ROOT_DIR}/slots"
SLOT_A="${SLOTS_DIR}/slot-a"
SLOT_B="${SLOTS_DIR}/slot-b"
BACKUPS_DIR="${ROOT_DIR}/backups"
STATE_DIR="${ROOT_DIR}/state"
CURRENT_LINK="${ROOT_DIR}/current"
STATE_FILE="${STATE_DIR}/appliance-state.json"
PAIRING_FILE="${STATE_DIR}/pairing.code"

mkdir -p "$DATA_DIR" "$SLOT_A" "$SLOT_B" "$BACKUPS_DIR" "$STATE_DIR"
chmod 0700 "$DATA_DIR" "$BACKUPS_DIR" "$STATE_DIR"

# Seed initial slot-a binary only if slot-a is still empty.
if [ -n "$SEED_BINARY" ] && [ ! -e "${SLOT_A}/linyan-daemon" ]; then
  cp "$SEED_BINARY" "${SLOT_A}/linyan-daemon.tmp.$$"
  chmod 0755 "${SLOT_A}/linyan-daemon.tmp.$$"
  mv -f "${SLOT_A}/linyan-daemon.tmp.$$" "${SLOT_A}/linyan-daemon"
fi

if [ ! -e "${SLOT_A}/VERSION" ]; then
  printf '%s\n' "$APP_VERSION" > "${SLOT_A}/VERSION"
fi

# Ensure relative current symlink exists without clobbering an active A/B swap.
if [ ! -L "$CURRENT_LINK" ] && [ ! -e "$CURRENT_LINK" ]; then
  ln -s "slots/slot-a" "$CURRENT_LINK"
fi

# Idempotency check: never overwrite an already-initialized appliance or rotate pairing code.
if [ -f "$STATE_FILE" ]; then
  init_flag="$(json_get_bool "$STATE_FILE" "initialized")"
  if [ "$init_flag" = "true" ]; then
    echo "first-boot: already initialized at ${ROOT_DIR} (idempotent no-op)"
    exit 0
  fi
fi

# Generate CSPRNG identifiers; persist only the SHA-256 hash in appliance-state.json.
device_id="ly_dev_$(csprng_hex 8)"
pairing_code="ly_pair_$(csprng_hex 16)"
pairing_hash="$(sha256_string "$pairing_code")"
now_utc="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"

# Atomically write one-time pairing code with strict 0600 permissions.
tmp_pair="${STATE_DIR}/.pairing.code.tmp.$$"
printf '%s\n' "$pairing_code" > "$tmp_pair"
chmod 0600 "$tmp_pair"
mv -f "$tmp_pair" "$PAIRING_FILE"

# Atomically write canonical appliance state JSON (no plaintext pairing code).
esc_root="$(json_escape "$ROOT_DIR")"
esc_ver="$(json_escape "$APP_VERSION")"
esc_addr="$(json_escape "$LISTEN_ADDR")"
esc_pair_file="$(json_escape "$PAIRING_FILE")"

tmp_state="${STATE_DIR}/.appliance-state.json.tmp.$$"
cat > "$tmp_state" <<EOF
{
  "initialized": true,
  "product": "Linyan",
  "device_id": "${device_id}",
  "active_slot": "a",
  "previous_slot": "",
  "current_version": "${esc_ver}",
  "previous_version": "",
  "listen_addr": "${esc_addr}",
  "allow_lan": ${ALLOW_LAN},
  "anonymous_public_access": false,
  "pairing_code_sha256": "${pairing_hash}",
  "pairing_code_file": "${esc_pair_file}",
  "root_dir": "${esc_root}",
  "last_rollback_reason": "",
  "last_rollback_at": "",
  "created_at": "${now_utc}",
  "updated_at": "${now_utc}"
}
EOF
chmod 0600 "$tmp_state"
mv -f "$tmp_state" "$STATE_FILE"

echo "first-boot: initialized Linyan appliance at ${ROOT_DIR} (device_id=${device_id}, slot=a, version=${APP_VERSION})"
echo "first-boot: one-time LAN pairing code written to ${PAIRING_FILE} (mode 0600)"
