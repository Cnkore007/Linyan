#!/usr/bin/env bash
# Pure-bash test suite for 灵衍 · Linyan standalone appliance scripts (SP-09 / M4).
# Runs cleanly on macOS (bash 3.2+) and Linux without Docker or root.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd -P)"
FIRST_BOOT="${SCRIPT_DIR}/first-boot.sh"
CTL="${SCRIPT_DIR}/linyan-os-ctl.sh"

TMPDIR_BASE="$(mktemp -d "${TMPDIR:-/tmp}/linyan-os-test.XXXXXX")"
SERVER_PIDS=()
PASS_COUNT=0
FAIL_COUNT=0

cleanup() {
  local pid
  if [ "${#SERVER_PIDS[@]}" -gt 0 ]; then
    for pid in "${SERVER_PIDS[@]}"; do
      if kill -0 "$pid" 2>/dev/null; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
      fi
    done
  fi
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT

pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  printf '  PASS: %s\n' "$1"
}

fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  printf '  FAIL: %s\n' "$1" >&2
}

assert_eq() {
  local desc="$1"
  local actual="$2"
  local expected="$3"
  if [ "$actual" = "$expected" ]; then
    pass "$desc"
  else
    fail "$desc (expected='$expected', actual='$actual')"
  fi
}

assert_fails() {
  local desc="$1"
  shift
  if "$@" >/dev/null 2>&1; then
    fail "$desc (expected non-zero exit, got 0)"
  else
    pass "$desc"
  fi
}

file_mode() {
  local path="$1"
  if stat -f "%Lp" "$path" >/dev/null 2>&1; then
    stat -f "%Lp" "$path"
  else
    stat -c "%a" "$path"
  fi
}

sha256_file() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$path" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$path" | awk '{print $1}'
  else
    openssl dgst -sha256 -r "$path" | awk '{print $1}'
  fi
}

json_field() {
  local file="$1"
  local key="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); v=d.get(sys.argv[2],""); print(str(v).lower() if isinstance(v,bool) else v)' "$file" "$key"
  else
    sed -En "s/^[[:space:]]*\"${key}\"[[:space:]]*:[[:space:]]*\"?([^\",]*)\"?.*/\1/p" "$file" | head -n 1
  fi
}

# Start a tiny loopback HTTP health server returning the given status code.
# Prints the allocated port to stdout and records the PID in SERVER_PIDS.
start_health_server() {
  local status_code="$1"
  local port_file="${TMPDIR_BASE}/port.${status_code}.$$.$RANDOM"
  python3 - "$status_code" "$port_file" <<'PY' >/dev/null 2>&1 &
import http.server, sys
code = int(sys.argv[1])
port_file = sys.argv[2]

class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        if code == 200:
            self.wfile.write(b'{"status":"ok","service":"linyan-daemon"}')
        else:
            self.wfile.write(b'{"status":"error"}')
    def log_message(self, format, *args):
        pass

srv = http.server.HTTPServer(("127.0.0.1", 0), H)
with open(port_file, "w") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PY
  local pid=$!
  SERVER_PIDS+=("$pid")
  local tries=0
  while [ ! -s "$port_file" ] && [ "$tries" -lt 40 ]; do
    sleep 0.05 2>/dev/null || sleep 1
    tries=$((tries + 1))
  done
  if [ ! -s "$port_file" ]; then
    echo "error: failed to start health test server" >&2
    exit 1
  fi
  cat "$port_file"
}

echo "Running Linyan standalone appliance tests (tmp=${TMPDIR_BASE})"

# 1. Non-loopback guard on first-boot.sh
echo "[1/7] Non-loopback exposure guard"
ROOT_GUARD="${TMPDIR_BASE}/guard"
assert_fails "reject non-loopback without --allow-lan" "$FIRST_BOOT" --root "$ROOT_GUARD" --listen-addr "0.0.0.0:41930"
"$FIRST_BOOT" --root "${TMPDIR_BASE}/lan" --listen-addr "192.168.1.50:41930" --allow-lan >/dev/null
assert_eq "allow-lan sets allow_lan=true" "$(json_field "${TMPDIR_BASE}/lan/state/appliance-state.json" "allow_lan")" "true"
assert_eq "allow-lan keeps anonymous_public_access=false" "$(json_field "${TMPDIR_BASE}/lan/state/appliance-state.json" "anonymous_public_access")" "false"

# 2. Idempotent first-boot & pairing code (0600 perms, hash-only in state JSON)
echo "[2/7] Idempotent first-boot & LAN pairing code"
ROOT="${TMPDIR_BASE}/appliance"
SEED_BIN="${TMPDIR_BASE}/seed-daemon.sh"
printf '#!/bin/sh\necho "seed-0.1.0"\n' > "$SEED_BIN"
chmod 0755 "$SEED_BIN"

"$FIRST_BOOT" --root "$ROOT" --version "0.1.0" --seed-binary "$SEED_BIN" >/dev/null
for d in data slots/slot-a slots/slot-b backups state; do
  if [ -d "${ROOT}/${d}" ]; then
    pass "directory created: ${d}"
  else
    fail "directory missing: ${d}"
  fi
done
assert_eq "current symlink points to slots/slot-a" "$(readlink "${ROOT}/current")" "slots/slot-a"

STATE_FILE="${ROOT}/state/appliance-state.json"
PAIR_FILE="${ROOT}/state/pairing.code"
assert_eq "pairing.code mode is 0600" "$(file_mode "$PAIR_FILE")" "600"
assert_eq "appliance-state.json mode is 0600" "$(file_mode "$STATE_FILE")" "600"

PAIR_CODE="$(cat "$PAIR_FILE")"
case "$PAIR_CODE" in
  ly_pair_*) pass "pairing code uses ly_pair_ prefix" ;;
  *) fail "pairing code missing ly_pair_ prefix: ${PAIR_CODE}" ;;
esac
if grep -q "$PAIR_CODE" "$STATE_FILE"; then
  fail "raw pairing code leaked into appliance-state.json"
else
  pass "appliance-state.json stores only hash, not raw pairing code"
fi
assert_eq "initialized=true" "$(json_field "$STATE_FILE" "initialized")" "true"
assert_eq "anonymous_public_access=false" "$(json_field "$STATE_FILE" "anonymous_public_access")" "false"
DEVICE_ID_1="$(json_field "$STATE_FILE" "device_id")"

if command -v python3 >/dev/null 2>&1; then
  if python3 -m json.tool "$STATE_FILE" >/dev/null 2>&1; then
    pass "appliance-state.json is valid JSON"
  else
    fail "appliance-state.json is invalid JSON"
  fi
fi

# Re-run first-boot.sh to verify idempotency.
"$FIRST_BOOT" --root "$ROOT" --version "9.9.9" >/dev/null
assert_eq "second first-boot preserves pairing code" "$(cat "$PAIR_FILE")" "$PAIR_CODE"
assert_eq "second first-boot preserves device_id" "$(json_field "$STATE_FILE" "device_id")" "$DEVICE_ID_1"
assert_eq "second first-boot preserves version" "$(json_field "$STATE_FILE" "current_version")" "0.1.0"

# 3. Status & rollback guard before any upgrade
echo "[3/7] Status and un-upgraded rollback guard"
STATUS_OUT="${TMPDIR_BASE}/status.json"
"$CTL" --root "$ROOT" status > "$STATUS_OUT"
assert_eq "status reports active_slot=a" "$(json_field "$STATUS_OUT" "active_slot")" "a"
assert_eq "status reports current_version=0.1.0" "$(json_field "$STATUS_OUT" "current_version")" "0.1.0"
assert_fails "rollback fails cleanly without previous_slot" "$CTL" --root "$ROOT" rollback

# 4. A/B upgrade success on healthy probe + SHA-256 verification
echo "[4/7] A/B upgrade success on healthy probe"
BIN_V2="${TMPDIR_BASE}/daemon-0.2.0.sh"
printf '#!/bin/sh\necho "daemon-0.2.0"\n' > "$BIN_V2"
chmod 0755 "$BIN_V2"
BIN_V2_SHA="$(sha256_file "$BIN_V2")"

assert_fails "upgrade rejects SHA-256 mismatch" \
  "$CTL" --root "$ROOT" upgrade --version "0.2.0" --binary "$BIN_V2" \
  --expect-sha256 "0000000000000000000000000000000000000000000000000000000000000000"
assert_eq "mismatch leaves current on slot-a" "$(readlink "${ROOT}/current")" "slots/slot-a"

HEALTH_OK_PORT="$(start_health_server 200)"
"$CTL" --root "$ROOT" upgrade \
  --version "0.2.0" \
  --binary "$BIN_V2" \
  --expect-sha256 "$BIN_V2_SHA" \
  --health-url "http://127.0.0.1:${HEALTH_OK_PORT}/api/health" \
  --health-timeout 2 \
  --health-retries 2 >/dev/null

assert_eq "healthy upgrade swaps current to slots/slot-b" "$(readlink "${ROOT}/current")" "slots/slot-b"
assert_eq "state active_slot=b" "$(json_field "$STATE_FILE" "active_slot")" "b"
assert_eq "state previous_slot=a" "$(json_field "$STATE_FILE" "previous_slot")" "a"
assert_eq "state current_version=0.2.0" "$(json_field "$STATE_FILE" "current_version")" "0.2.0"
assert_eq "state previous_version=0.1.0" "$(json_field "$STATE_FILE" "previous_version")" "0.1.0"
MARKER_COUNT="$(ls -1 "${ROOT}/backups"/pre-upgrade-*.marker 2>/dev/null | wc -l | tr -d '[:space:]')"
assert_eq "pre-upgrade marker created" "$MARKER_COUNT" "1"

# 5. Automatic rollback on failing health probe
echo "[5/7] Automatic rollback on failing health probe"
BIN_V3="${TMPDIR_BASE}/daemon-0.3.0.sh"
printf '#!/bin/sh\necho "daemon-0.3.0-broken"\n' > "$BIN_V3"
chmod 0755 "$BIN_V3"
HEALTH_FAIL_PORT="$(start_health_server 500)"

assert_fails "failing health probe returns non-zero" \
  "$CTL" --root "$ROOT" upgrade \
  --version "0.3.0" \
  --binary "$BIN_V3" \
  --health-url "http://127.0.0.1:${HEALTH_FAIL_PORT}/api/health" \
  --health-timeout 1 \
  --health-retries 2

assert_eq "auto-rollback restores current to slots/slot-b" "$(readlink "${ROOT}/current")" "slots/slot-b"
assert_eq "auto-rollback keeps active_slot=b" "$(json_field "$STATE_FILE" "active_slot")" "b"
assert_eq "auto-rollback keeps current_version=0.2.0" "$(json_field "$STATE_FILE" "current_version")" "0.2.0"
assert_eq "auto-rollback restores previous slot-a VERSION=0.1.0" "$(cat "${ROOT}/slots/slot-a/VERSION")" "0.1.0"
RB_REASON="$(json_field "$STATE_FILE" "last_rollback_reason")"
if [ -n "$RB_REASON" ]; then
  pass "auto-rollback records last_rollback_reason"
else
  fail "auto-rollback did not record last_rollback_reason"
fi
LAST_MARKER="$(ls -1 "${ROOT}/backups"/pre-upgrade-*-to-0.3.0.marker 2>/dev/null | tail -n 1 || true)"
if [ -n "$LAST_MARKER" ] && grep -q '^result=rolled_back$' "$LAST_MARKER"; then
  pass "marker records result=rolled_back"
else
  fail "marker missing result=rolled_back"
fi

# 6. Manual rollback back to slot-a (0.1.0)
echo "[6/7] Manual rollback & restore-check"
"$CTL" --root "$ROOT" rollback --reason "manual check" >/dev/null
assert_eq "manual rollback swaps current to slots/slot-a" "$(readlink "${ROOT}/current")" "slots/slot-a"
assert_eq "manual rollback sets active_slot=a" "$(json_field "$STATE_FILE" "active_slot")" "a"
assert_eq "manual rollback restores current_version=0.1.0" "$(json_field "$STATE_FILE" "current_version")" "0.1.0"

# Offline restore-check without touching live SQLite file.
LIVE_DB="${ROOT}/data/linyan.sqlite"
printf 'sentinel' > "$LIVE_DB"
DB_BEFORE="$(sha256_file "$LIVE_DB")"
ARCHIVE="${TMPDIR_BASE}/backup-test.linyan"
printf 'mock-linyan-archive-payload' > "$ARCHIVE"
RC_OUT="${TMPDIR_BASE}/restore-check.json"
"$CTL" --root "$ROOT" restore-check --archive "$ARCHIVE" > "$RC_OUT"
assert_eq "restore-check live_db_modified=false" "$(json_field "$RC_OUT" "live_db_modified")" "false"
assert_eq "restore-check read_only=true" "$(json_field "$RC_OUT" "read_only")" "true"
assert_eq "restore-check did not modify live DB" "$(sha256_file "$LIVE_DB")" "$DB_BEFORE"

# 7. Invalid / missing input handling
echo "[7/7] Safe handling of missing and invalid inputs"
EMPTY_ARC="${TMPDIR_BASE}/empty.linyan"
: > "$EMPTY_ARC"
WRONG_EXT="${TMPDIR_BASE}/backup.tar"
printf 'data' > "$WRONG_EXT"

assert_fails "restore-check rejects missing archive" "$CTL" --root "$ROOT" restore-check --archive "${TMPDIR_BASE}/nope.linyan"
assert_fails "restore-check rejects empty archive" "$CTL" --root "$ROOT" restore-check --archive "$EMPTY_ARC"
assert_fails "restore-check rejects non-.linyan extension" "$CTL" --root "$ROOT" restore-check --archive "$WRONG_EXT"
assert_fails "upgrade rejects missing --version" "$CTL" --root "$ROOT" upgrade --binary "$BIN_V2"
assert_fails "upgrade rejects unsafe --version" "$CTL" --root "$ROOT" upgrade --version "../evil" --binary "$BIN_V2"
assert_fails "upgrade rejects nonexistent --binary" "$CTL" --root "$ROOT" upgrade --version "0.4.0" --binary "${TMPDIR_BASE}/missing"
assert_fails "upgrade rejects invalid --expect-sha256" "$CTL" --root "$ROOT" upgrade --version "0.4.0" --binary "$BIN_V2" --expect-sha256 "not-hex"
assert_fails "status fails on uninitialized root" "$CTL" --root "${TMPDIR_BASE}/uninit" status
assert_fails "unknown command rejected" "$CTL" --root "$ROOT" bogus-cmd

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
if [ "$FAIL_COUNT" -ne 0 ]; then
  exit 1
fi
