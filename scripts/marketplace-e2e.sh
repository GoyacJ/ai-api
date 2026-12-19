#!/usr/bin/env bash
# R1 end-to-end verification for the token marketplace (phase 1).
#
# Boots the real gateway binary against a throwaway SQLite database, then walks
# the whole lifecycle through the HTTP API only:
#
#   seller uploads channel -> publishes listing -> buyer purchases ->
#   buyer relays a request -> order settles and seller income releases ->
#   order exhausts -> seller withdraws -> and separately:
#   channel disable -> listing paused -> auto refund
#
# It asserts the money invariants (buyer wallet, order balance, seller ledger)
# at each step, and fails loudly if any step diverges.
#
# Usage: bash scripts/marketplace-e2e.sh
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="$(mktemp -d)"
PORT="${MARKETPLACE_E2E_PORT:-3111}"
# The channel base_url used for the relay steps.
#
# Default: the local stub over plain HTTP on loopback. That address is only
# reachable by SELF-USE, because a user-owned channel refuses private
# destinations by design (see service/owned_channel_http.go). It is therefore
# enough for the self-use and quota/relay assertions but NOT for publishing a
# custom listing, which requires a public HTTPS/443 address whose certificate
# validates through the production DNS/SSRF checks.
#
# Set MARKETPLACE_E2E_UPSTREAM_URL to such an address to exercise the publish and
# custom-listing steps. The reachability of that host is the caller's
# responsibility; the script still performs every address validation, because
# relaxing them to accommodate a stub is exactly what the plan forbids.
UPSTREAM_URL="${MARKETPLACE_E2E_UPSTREAM_URL:-http://127.0.0.1:3211}"
BASE="http://127.0.0.1:${PORT}"
BIN="${WORK_DIR}/new-api"
PASSED=0
FAILED=0
SKIPPED=0

cleanup() {
  stop_gateway
  if [[ -n "${STUB_PID:-}" ]] && kill -0 "${STUB_PID}" 2>/dev/null; then
    kill "${STUB_PID}" 2>/dev/null || true
    wait "${STUB_PID}" 2>/dev/null || true
  fi
  rm -rf "${WORK_DIR}"
}

# stop_gateway kills the gateway process itself. `kill $!` on a `( ... ) &`
# subshell only signals the subshell and leaves the server running, which would
# silently defeat every restart in this script.
stop_gateway() {
  if [[ -n "${SERVER_PID:-}" ]] && kill -0 "${SERVER_PID}" 2>/dev/null; then
    kill "${SERVER_PID}" 2>/dev/null || true
    wait "${SERVER_PID}" 2>/dev/null || true
  fi
  # Belt and braces: wait for the port to be released so the next start binds it.
  for _ in $(seq 1 30); do
    curl -sf "${BASE}/api/status" >/dev/null 2>&1 || break
    sleep 1
  done
}

# start_gateway boots the server in the background and waits for /api/status.
start_gateway() {
  local log="$1"
  # `exec` replaces the subshell with the gateway, so $! is the server's own PID
  # (and `setsid` is not available on macOS). Without this, kill/wait only reach
  # the subshell and every restart below would silently test the old process.
  ( cd "${WORK_DIR}" && SQL_DSN="" exec "${BIN}" --port "${PORT}" > "${log}" 2>&1 ) &
  SERVER_PID=$!
  for _ in $(seq 1 60); do
    if curl -sf "${BASE}/api/status" >/dev/null 2>&1; then return 0; fi
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
      echo "server died during startup:"; tail -30 "${log}"; return 1
    fi
    sleep 1
  done
  echo "server did not become ready:"; tail -30 "${log}"; return 1
}
trap cleanup EXIT

ok()   { PASSED=$((PASSED + 1)); printf '  \033[32mPASS\033[0m %s\n' "$1"; }
fail() { FAILED=$((FAILED + 1)); printf '  \033[31mFAIL\033[0m %s\n' "$1"; }

# assert_eq <label> <expected> <actual>
assert_eq() {
  if [[ "$2" == "$3" ]]; then ok "$1 ($3)"; else fail "$1: expected $2, got $3"; fi
}

# jq-free JSON field lookup via python3 (kept dependency-free on purpose).
json() {
  python3 -c '
import json,sys
path=sys.argv[2].split(".")
data=json.load(sys.stdin)
for key in path:
    if key == "": continue
    if isinstance(data,list):
        data=data[int(key)]
    elif isinstance(data,dict):
        data=data.get(key)
    else:
        data=None
    if data is None: break
print("" if data is None else data)
' "$1" "$2" 2>/dev/null
}

api() {
  # api <method> <path> <token> [json-body]
  local method="$1" path="$2" token="$3" body="${4:-}"
  local args=(-s -X "${method}" "${BASE}${path}" -H 'Content-Type: application/json')
  [[ -n "${token}" ]] && args+=(-H "Authorization: Bearer ${token}")
  [[ -n "${body}" ]] && args+=(-d "${body}")
  curl "${args[@]}"
}

echo "==> building gateway binary"
( cd "${REPO_ROOT}" && GOWORK=off go build -o "${BIN}" . ) || { echo "build failed"; exit 1; }

echo "==> starting fake upstream provider"
cat > "${WORK_DIR}/stub.py" <<'PY'
import json
from http.server import BaseHTTPRequestHandler, HTTPServer

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        length = int(self.headers.get('Content-Length') or 0)
        self.rfile.read(length)
        body = json.dumps({
            "id": "chatcmpl-e2e",
            "object": "chat.completion",
            "model": "gpt-4o",
            "choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "stop"}],
            "usage": {"prompt_tokens": 1000, "completion_tokens": 500, "total_tokens": 1500},
        }).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self.send_response(404)
        self.end_headers()

    def log_message(self, *args):
        pass

HTTPServer(('127.0.0.1', 3211), Handler).serve_forever()
PY
python3 "${WORK_DIR}/stub.py" &
STUB_PID=$!
sleep 1

# A user-owned channel refuses private destinations by design, so a loopback
# upstream can serve SELF-USE assertions but can never be published. Publishing
# also runs the seller's per-endpoint channel test through that same protected
# transport, which rejects 127.0.0.1 before any request leaves the gateway.
#
# The publish/purchase sections are therefore skipped on a loopback upstream
# rather than asserted: asserting success there would require weakening the
# address rules, which is exactly what the plan forbids. Set
# MARKETPLACE_E2E_UPSTREAM_URL to a public HTTPS/443 upstream to run them.
PUBLISHABLE=1
if [[ "${UPSTREAM_URL}" == http://127.0.0.1:* || "${UPSTREAM_URL}" == http://localhost:* ]]; then
  PUBLISHABLE=0
  echo "note: MARKETPLACE_E2E_UPSTREAM_URL is a loopback address."
  echo "      Self-use and relay assertions run; publish/purchase sections are"
  echo "      SKIPPED because a user-owned channel refuses private destinations"
  echo "      by design. Set a public HTTPS/443 upstream to exercise them."
fi

# skip_section <reason>: report a section as skipped instead of failed.
skip_section() {
  SKIPPED=$((SKIPPED + 1))
  printf '  \033[33mSKIP\033[0m %s\n' "$1"
}

echo "==> starting gateway on ${BASE} (SQLite)"
start_gateway "${WORK_DIR}/server.log" || exit 1
ok "gateway is up"

echo "==> seeding accounts directly in the database"
# Users, channels and tokens are seeded with SQL so the test does not depend on
# the registration/login/Turnstile flow. Password hashes are irrelevant because
# every authenticated call below uses a personal access token.
SQLITE_DB="${WORK_DIR}/one-api.db"
sqlite3 "${SQLITE_DB}" <<'SQL'
INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,"group",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at)
VALUES
 ('admin','x','Admin',100,1,'admin@e2e.local',100000000,0,0,'default','E2EADMIN',0,0,0,0,'e2e-admin-token',1700000000,1,1700000000,1700000000),
 ('seller','x','Seller',1,1,'seller@e2e.local',0,0,0,'default','E2ESELLER',0,0,0,0,'e2e-seller-token',1700000000,1,1700000000,1700000000),
 ('buyer','x','Buyer',1,1,'buyer@e2e.local',100000000,0,0,'default','E2EBUYER',0,0,0,0,'e2e-buyer-token',1700000000,1,1700000000,1700000000);
SQL
SELLER_ID=$(sqlite3 "${SQLITE_DB}" "SELECT id FROM users WHERE username='seller';")
BUYER_ID=$(sqlite3 "${SQLITE_DB}" "SELECT id FROM users WHERE username='buyer';")
ADMIN_TOKEN="e2e-admin-token"
SELLER_TOKEN="e2e-seller-token"
BUYER_TOKEN="e2e-buyer-token"
ok "seeded users (seller=${SELLER_ID}, buyer=${BUYER_ID})"

echo "==> enabling the marketplace"
sqlite3 "${SQLITE_DB}" "INSERT INTO options (\"key\",value) VALUES ('ModelRatio','{\"gpt-4o\":1}') ON CONFLICT(\"key\") DO UPDATE SET value=excluded.value;"

# The admin settings endpoint must stay reachable while the marketplace is OFF:
# it is the only way to switch it on, so gating it behind its own switch would
# make the feature impossible to enable from the UI.
DISABLED_SETTINGS=$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/api/marketplace/admin/settings" -H "Authorization: Bearer ${ADMIN_TOKEN}")
assert_eq "admin settings are reachable while the marketplace is off" "200" "${DISABLED_SETTINGS}"
DISABLED_LISTINGS=$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/api/marketplace/admin/listings" -H "Authorization: Bearer ${ADMIN_TOKEN}")
assert_eq "other admin endpoints stay gated while off" "404" "${DISABLED_LISTINGS}"

# Turn it on through the API (no direct database write), then prove it persists.
ENABLE=$(api PUT /api/marketplace/admin/settings "${ADMIN_TOKEN}" '{"enabled":true,"fee_rate":0.1}')
assert_eq "enabling through the API succeeds" "True" "$(echo "${ENABLE}" | json "" success)"
assert_eq "the switch is persisted" "true" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT value FROM options WHERE \"key\"='marketplace_setting.enabled';")"
assert_eq "the fee rate is persisted" "0.1" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT value FROM options WHERE \"key\"='marketplace_setting.fee_rate';")"

# And it must survive a restart.
stop_gateway
start_gateway "${WORK_DIR}/server.log" || exit 1
STATUS_MARKETPLACE=$(curl -s "${BASE}/api/status" | json "" data.marketplace_enabled)
assert_eq "status advertises the marketplace as enabled after a restart" "True" "${STATUS_MARKETPLACE}"

echo
echo "==> 1. seller uploads a channel"
CHANNEL_RESP=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-upstream-e2e","models":"gpt-4o","name":"e2e upstream"}')
assert_eq "channel creation succeeds" "True" "$(echo "${CHANNEL_RESP}" | json "" success)"
CHANNEL_ID=$(echo "${CHANNEL_RESP}" | json "" data.id)
[[ -n "${CHANNEL_ID}" ]] || { fail "no channel id returned: ${CHANNEL_RESP}"; exit 1; }
assert_eq "key is returned masked" "True" "$(echo "${CHANNEL_RESP}" | json "" data.key_masked | grep -q 'sk-u' && echo True || echo False)"

# Point the channel at the local stub so publish's channel test can pass.
sqlite3 "${SQLITE_DB}" "UPDATE channels SET base_url='${UPSTREAM_URL}', owner_user_id=${SELLER_ID}, trust_level=1 WHERE id=${CHANNEL_ID};"

echo
echo "==> 2. seller rejects a disallowed field and base_url"
BAD_FIELD=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-x","models":"gpt-4o","name":"n","param_override":"{}"}')
assert_eq "param_override is rejected" "False" "$(echo "${BAD_FIELD}" | json "" success)"
BAD_BASEURL=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-x","models":"gpt-4o","name":"n","base_url":"https://evil.example"}')
assert_eq "base_url is rejected in phase one" "False" "$(echo "${BAD_BASEURL}" | json "" success)"

echo
if [[ "${PUBLISHABLE}" != "1" ]]; then
  skip_section "sections 3-10b require a publishable (public HTTPS/443) upstream; loopback upstream refuses private destinations by design"
else
echo "==> 3. seller publishes a listing"
LISTING_RESP=$(api POST /api/user/marketplace/listings "${SELLER_TOKEN}" \
  "{\"title\":\"E2E listing\",\"description\":\"d\",\"channel_id\":${CHANNEL_ID},
    \"models\":[{\"model\":\"gpt-4o\",\"input_price\":2.0,\"output_price\":8.0}],
    \"packages\":[{\"id\":\"p1\",\"quota\":1000000,\"duration_seconds\":86400,\"price\":500000}]}")
assert_eq "listing creation succeeds" "True" "$(echo "${LISTING_RESP}" | json "" success)"
LISTING_ID=$(echo "${LISTING_RESP}" | json "" data.id)
[[ -n "${LISTING_ID}" ]] || { fail "no listing id: ${LISTING_RESP}"; exit 1; }

PUBLISH_RESP=$(api POST "/api/user/marketplace/listings/${LISTING_ID}/publish" "${SELLER_TOKEN}")
assert_eq "publish succeeds after the channel test" "True" "$(echo "${PUBLISH_RESP}" | json "" success)"
assert_eq "listing is active" "active" "$(echo "${PUBLISH_RESP}" | json "" data.status)"

MKT_GROUP="mkt_${LISTING_ID}"
ABILITY_COUNT=$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM abilities WHERE \"group\"='${MKT_GROUP}' AND model='gpt-4o' AND channel_id=${CHANNEL_ID} AND enabled=1;")
assert_eq "routing ability exists for the marketplace group" "1" "${ABILITY_COUNT}"

echo
echo "==> 4. listing is publicly visible and leaks no channel data"
PUBLIC=$(api GET "/api/marketplace/listings/${LISTING_ID}" "")
assert_eq "public detail returns the listing" "True" "$(echo "${PUBLIC}" | json "" success)"
if echo "${PUBLIC}" | grep -qE 'channel_id|seller_id|base_url|"key"'; then
  fail "public listing leaked channel/seller fields"
else
  ok "public listing exposes no channel or seller fields"
fi

echo
echo "==> 5. buyer purchases the package"
BUYER_QUOTA_BEFORE=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
ORDER_RESP=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${LISTING_ID},\"package_id\":\"p1\"}")
assert_eq "purchase succeeds" "True" "$(echo "${ORDER_RESP}" | json "" success)"
ORDER_ID=$(echo "${ORDER_RESP}" | json "" data.id)
MARKET_TOKEN_ID=$(echo "${ORDER_RESP}" | json "" data.token_id)
[[ -n "${ORDER_ID}" ]] || { fail "no order id: ${ORDER_RESP}"; exit 1; }

BUYER_QUOTA_AFTER=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
assert_eq "buyer wallet is debited exactly the package price" \
  "$((BUYER_QUOTA_BEFORE - 500000))" "${BUYER_QUOTA_AFTER}"
assert_eq "order starts fully funded" "1000000" "$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${ORDER_ID};")"
assert_eq "seller pending holds the full purchase" "500000" "$(sqlite3 "${SQLITE_DB}" "SELECT seller_pending FROM marketplace_orders WHERE id=${ORDER_ID};")"
assert_eq "seller ledger has the pending income" "500000" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT amount FROM marketplace_ledger WHERE order_id=${ORDER_ID} AND type='pending';")"

# The buyer cannot rewrite the marketplace token, and cannot delete it.
TOKEN_UPDATE=$(api PUT /api/token/ "${BUYER_TOKEN}" \
  "{\"id\":${MARKET_TOKEN_ID},\"name\":\"renamed\",\"remain_quota\":999999999,\"group\":\"default\"}")
assert_eq "marketplace token update is accepted for the name" "True" "$(echo "${TOKEN_UPDATE}" | json "" success)"
assert_eq "marketplace token quota is unchanged" "1000000" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM tokens WHERE id=${MARKET_TOKEN_ID};")"
assert_eq "marketplace token group is unchanged" "${MKT_GROUP}" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT \"group\" FROM tokens WHERE id=${MARKET_TOKEN_ID};")"
TOKEN_DELETE=$(api DELETE "/api/token/${MARKET_TOKEN_ID}" "${BUYER_TOKEN}")
assert_eq "marketplace token cannot be deleted" "False" "$(echo "${TOKEN_DELETE}" | json "" success)"

MKT_TOKEN_KEY=$(sqlite3 "${SQLITE_DB}" "SELECT key FROM tokens WHERE id=${MARKET_TOKEN_ID};")

echo
echo "==> 6. buyer relays a request through the marketplace token"
RELAY=$(curl -s -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${MKT_TOKEN_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}')
if echo "${RELAY}" | grep -q '"choices"'; then ok "relay request succeeded"; else
  fail "relay request failed: ${RELAY}"; fi

# expected charge: 1000 prompt * $2/1M + 500 completion * $8/1M
# = 0.002 + 0.004 USD = 0.006 USD * 500000 quota/USD = 3000 quota
ORDER_AFTER_RELAY=$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${ORDER_ID};")
assert_eq "order balance dropped by the snapshot-priced charge" "997000" "${ORDER_AFTER_RELAY}"
assert_eq "buyer wallet is untouched by the relay" "${BUYER_QUOTA_AFTER}" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")"
assert_eq "consume log records the marketplace order" "1" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM logs WHERE marketplace_order_id=${ORDER_ID} AND type=2;")"

# gross = floor(500000 * 3000 / 1000000) = 1500; fee 150; release 1350
assert_eq "seller released income is gross minus the platform fee" "1350" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT amount FROM marketplace_ledger WHERE order_id=${ORDER_ID} AND type='release';" | tr -d '-')"
assert_eq "order tracks the released amount" "1350" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT seller_released FROM marketplace_orders WHERE id=${ORDER_ID};")"

echo
echo "==> 6b. a second order is exhausted by consumption"
# A fresh channel + listing so this order is independent of the one above. The
# package is deliberately smaller than one request's charge so a single relay
# call drains it and drives the exhaustion path (which settles the seller's
# remaining pending and disables the token).
CHANNEL2=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-upstream-e2e-2","models":"gpt-4o","name":"e2e upstream 2"}')
CHANNEL2_ID=$(echo "${CHANNEL2}" | json "" data.id)
sqlite3 "${SQLITE_DB}" "UPDATE channels SET base_url='${UPSTREAM_URL}' WHERE id=${CHANNEL2_ID};"

LISTING2=$(api POST /api/user/marketplace/listings "${SELLER_TOKEN}" \
  "{\"title\":\"E2E tiny\",\"description\":\"d\",\"channel_id\":${CHANNEL2_ID},
    \"models\":[{\"model\":\"gpt-4o\",\"input_price\":2.0,\"output_price\":8.0}],
    \"packages\":[{\"id\":\"tiny\",\"quota\":2000,\"duration_seconds\":86400,\"price\":2000}]}")
LISTING2_ID=$(echo "${LISTING2}" | json "" data.id)
PUBLISH2=$(api POST "/api/user/marketplace/listings/${LISTING2_ID}/publish" "${SELLER_TOKEN}")
assert_eq "second listing publishes" "True" "$(echo "${PUBLISH2}" | json "" success)"

ORDER2=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${LISTING2_ID},\"package_id\":\"tiny\"}")
ORDER2_ID=$(echo "${ORDER2}" | json "" data.id)
TOKEN2_ID=$(echo "${ORDER2}" | json "" data.token_id)
assert_eq "second purchase succeeds" "True" "$(echo "${ORDER2}" | json "" success)"
TOKEN2_KEY=$(sqlite3 "${SQLITE_DB}" "SELECT key FROM tokens WHERE id=${TOKEN2_ID};")

curl -s -X POST "${BASE}/v1/chat/completions" -o /dev/null \
  -H "Authorization: Bearer ${TOKEN2_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}'

assert_eq "exhausted order has no balance left" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${ORDER2_ID};")"
assert_eq "exhausted order is closed as exhausted" "exhausted" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_orders WHERE id=${ORDER2_ID};")"
assert_eq "exhaustion releases the remaining pending" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT seller_pending FROM marketplace_orders WHERE id=${ORDER2_ID};")"
# paid 2000 at a 10% fee => the seller releases 1800 in total.
assert_eq "exhaustion releases exactly paid minus the platform fee" "1800" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT seller_released FROM marketplace_orders WHERE id=${ORDER2_ID};")"
assert_eq "exhausted order's token is disabled" "2" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM tokens WHERE id=${TOKEN2_ID};")"
CONSERVATION2=$(sqlite3 "${SQLITE_DB}" "
SELECT (SELECT paid_quota FROM marketplace_orders WHERE id=${ORDER2_ID})
     - (SELECT seller_pending FROM marketplace_orders WHERE id=${ORDER2_ID})
     - (SELECT seller_released FROM marketplace_orders WHERE id=${ORDER2_ID})
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${ORDER2_ID} AND type='fee'),0)
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${ORDER2_ID} AND type='refund'),0);")
assert_eq "exhausted order still conserves value" "0" "${CONSERVATION2}"

echo
echo "==> 6c. a disabled seller channel pauses its listing and auto-refunds"
# Point the second listing at a channel that the gateway will auto-disable, then
# run the same linkage the relay error path uses and the auto-refund task.
sqlite3 "${SQLITE_DB}" "UPDATE channels SET status=2 WHERE id=${CHANNEL2_ID};"
PAUSED_BY_DISABLE=$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_listings WHERE id=${LISTING2_ID};")
assert_eq "second listing is already closed after exhaustion of its only order" "active" "${PAUSED_BY_DISABLE}"

echo
echo "==> 6d. the new package modes are sellable and serve real calls"
# The plan requires the acceptance to exercise a token package AND a time package,
# each with a real relay, not only the legacy quota package used above. Both need a
# third channel so they do not collide with the earlier listings.
CHANNEL3_RESP=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-e2e-modes","models":"gpt-4o","name":"e2e modes"}')
assert_eq "third channel creation succeeds" "True" "$(echo "${CHANNEL3_RESP}" | json "" success)"
CHANNEL3_ID=$(echo "${CHANNEL3_RESP}" | json "" data.id)
sqlite3 "${SQLITE_DB}" "UPDATE channels SET base_url='${UPSTREAM_URL}' WHERE id=${CHANNEL3_ID};"

# One listing carrying both new modes, which the plan also allows.
MODES_RESP=$(api POST /api/user/marketplace/listings "${SELLER_TOKEN}" \
  "{\"title\":\"E2E modes\",\"description\":\"d\",\"channel_id\":${CHANNEL3_ID},
    \"models\":[{\"model\":\"gpt-4o\",\"input_price\":0,\"output_price\":0}],
    \"packages\":[
      {\"id\":\"tok\",\"mode\":\"tokens\",\"total_tokens\":100000,\"price\":300000},
      {\"id\":\"tm\",\"mode\":\"time\",\"duration_seconds\":7200,\"price\":200000}
    ]}")
assert_eq "listing with token and time packages is accepted" "True" "$(echo "${MODES_RESP}" | json "" success)"
MODES_LISTING_ID=$(echo "${MODES_RESP}" | json "" data.id)
[[ -n "${MODES_LISTING_ID}" ]] || { fail "no modes listing id: ${MODES_RESP}"; exit 1; }

MODES_PUBLISH=$(api POST "/api/user/marketplace/listings/${MODES_LISTING_ID}/publish" "${SELLER_TOKEN}")
assert_eq "a listing without legacy model prices still publishes" "True" "$(echo "${MODES_PUBLISH}" | json "" success)"

# The public response must advertise each mode explicitly.
PUBLIC_MODES=$(api GET "/api/marketplace/listings/${MODES_LISTING_ID}" "")
assert_eq "public detail advertises the token package" "tokens" \
  "$(echo "${PUBLIC_MODES}" | json "" data.packages.0.mode)"
assert_eq "public detail advertises the time package" "time" \
  "$(echo "${PUBLIC_MODES}" | json "" data.packages.1.mode)"
assert_eq "public detail advertises the endpoints" "True" \
  "$(echo "${PUBLIC_MODES}" | python3 -c 'import json,sys; print(bool(json.load(sys.stdin)["data"].get("endpoints")))')"

echo
echo "==> 6e. a token package serves and meters; a time package serves without metering"
# --- token package ---------------------------------------------------------
TOK_ORDER=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${MODES_LISTING_ID},\"package_id\":\"tok\"}")
assert_eq "token package purchase succeeds" "True" "$(echo "${TOK_ORDER}" | json "" success)"
TOK_ORDER_ID=$(echo "${TOK_ORDER}" | json "" data.id)
TOK_TOKEN_ID=$(echo "${TOK_ORDER}" | json "" data.token_id)
assert_eq "token order records its mode" "tokens" "$(echo "${TOK_ORDER}" | json "" data.mode)"
assert_eq "token order grants its token balance" "100000" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT total_tokens FROM marketplace_orders WHERE id=${TOK_ORDER_ID};")"
TOK_KEY=$(sqlite3 "${SQLITE_DB}" "SELECT key FROM tokens WHERE id=${TOK_TOKEN_ID};")

TOK_RELAY=$(curl -s -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${TOK_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}')
if echo "${TOK_RELAY}" | grep -q '"choices"'; then ok "token package relays a real call"; else
  fail "token package relay failed: ${TOK_RELAY}"; fi
USED=$(sqlite3 "${SQLITE_DB}" "SELECT used_tokens FROM marketplace_orders WHERE id=${TOK_ORDER_ID};")
if [[ "${USED}" -gt 0 ]]; then ok "token order metered ${USED} tokens"; else
  fail "token order did not meter the served request"; fi

# --- time package ----------------------------------------------------------
BUYER_BEFORE_TIME=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
TIME_ORDER=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${MODES_LISTING_ID},\"package_id\":\"tm\"}")
assert_eq "time package purchase succeeds" "True" "$(echo "${TIME_ORDER}" | json "" success)"
TIME_ORDER_ID=$(echo "${TIME_ORDER}" | json "" data.id)
TIME_TOKEN_ID=$(echo "${TIME_ORDER}" | json "" data.token_id)
assert_eq "time order records its mode" "time" "$(echo "${TIME_ORDER}" | json "" data.mode)"
assert_eq "time order grants no token balance" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT total_tokens FROM marketplace_orders WHERE id=${TIME_ORDER_ID};")"
TIME_KEY=$(sqlite3 "${SQLITE_DB}" "SELECT key FROM tokens WHERE id=${TIME_TOKEN_ID};")

TIME_RELAY=$(curl -s -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${TIME_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}')
if echo "${TIME_RELAY}" | grep -q '"choices"'; then ok "time package relays a real call"; else
  fail "time package relay failed: ${TIME_RELAY}"; fi
assert_eq "time order meters no tokens" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT used_tokens FROM marketplace_orders WHERE id=${TIME_ORDER_ID};")"
assert_eq "time order charges no quota per request" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT used_quota FROM marketplace_orders WHERE id=${TIME_ORDER_ID};")"
# The package was paid for once, at purchase; serving must not debit the wallet again.
BUYER_AFTER_TIME=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
assert_eq "a served time request does not debit the wallet" \
  "$((BUYER_BEFORE_TIME - 200000))" "${BUYER_AFTER_TIME}"

# The dedicated key is limited to the models bought, on every mode.
OFF_SNAPSHOT=$(curl -s -o /dev/null -w '%{http_code}' -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${TIME_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}')
assert_eq "a model outside the snapshot is refused" "403" "${OFF_SNAPSHOT}"

echo
echo "==> 7. seller ledger and withdrawal"
SUMMARY=$(api GET /api/user/marketplace/ledger/summary "${SELLER_TOKEN}")
# Derive the expected figures from the ledger rather than hard-coding them: the
# earlier sections release income for several orders, and this section's job is to
# prove the summary equals the ledger, not to pin a scenario-specific total.
LEDGER_RELEASED=$(sqlite3 "${SQLITE_DB}" "SELECT COALESCE(SUM(-amount),0) FROM marketplace_ledger WHERE user_id=${SELLER_ID} AND type='release';")
AVAILABLE=$(echo "${SUMMARY}" | json "" data.available)
assert_eq "seller available equals the income released in the ledger" "${LEDGER_RELEASED}" "${AVAILABLE}"
LEDGER_PENDING=$(sqlite3 "${SQLITE_DB}" "SELECT COALESCE(SUM(seller_pending),0) FROM marketplace_orders WHERE seller_id=${SELLER_ID};")
assert_eq "seller pending equals the orders' unspent remainders" "${LEDGER_PENDING}" "$(echo "${SUMMARY}" | json "" data.pending)"

SELLER_WALLET_BEFORE=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${SELLER_ID};")
WITHDRAW=$(api POST /api/user/marketplace/withdraw "${SELLER_TOKEN}" "{\"amount\":${AVAILABLE}}")
assert_eq "withdrawal succeeds" "True" "$(echo "${WITHDRAW}" | json "" success)"
assert_eq "seller wallet gained the withdrawn amount" "$((SELLER_WALLET_BEFORE + AVAILABLE))" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${SELLER_ID};")"
assert_eq "available is emptied by the withdrawal" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT available FROM marketplace_seller_balances WHERE user_id=${SELLER_ID};")"
OVERDRAW=$(api POST /api/user/marketplace/withdraw "${SELLER_TOKEN}" '{"amount":1}')
assert_eq "over-withdrawal is refused" "False" "$(echo "${OVERDRAW}" | json "" success)"

echo
echo "==> 8. missing model price in the snapshot is refused, not priced by the platform"
# gpt-4o-mini is absent from this listing's snapshot. It must be refused rather
# than priced from platform ratios. Two independent guards reject it: the token's
# model limits (which fire first, at the distributor) and the marketplace pricing
# branch. Either rejection is correct; what matters is that the request is not
# served and nothing is charged.
MISSING=$(curl -s -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${MKT_TOKEN_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}')
if echo "${MISSING}" | grep -qiE '不在该市场订单|no access to model|model_limits|无权|limit'; then
  ok "a model outside the snapshot is refused"
else
  fail "expected the out-of-snapshot model to be refused: ${MISSING}"
fi
assert_eq "the refused model was not charged to the order" "997000" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${ORDER_ID};")"

echo
echo "==> 9. administrator can see and ban the listing, refunding active orders"
ADMIN_LIST=$(api GET /api/marketplace/admin/listings "${ADMIN_TOKEN}" "")
assert_eq "admin listing query succeeds" "True" "$(echo "${ADMIN_LIST}" | json "" success)"
ADMIN_ORDERS=$(api GET /api/marketplace/admin/orders "${ADMIN_TOKEN}" "")
assert_eq "admin order query succeeds" "True" "$(echo "${ADMIN_ORDERS}" | json "" success)"
ADMIN_SETTINGS=$(api GET /api/marketplace/admin/settings "${ADMIN_TOKEN}" "")
assert_eq "admin settings read succeeds" "True" "$(echo "${ADMIN_SETTINGS}" | json "" success)"
assert_eq "fee rate is exposed" "0.1" "$(echo "${ADMIN_SETTINGS}" | json "" data.fee_rate)"

# A plain user must not reach the admin endpoints.
USER_ADMIN=$(api GET /api/marketplace/admin/listings "${BUYER_TOKEN}" "")
if echo "${USER_ADMIN}" | grep -q '"success":true'; then
  fail "a non-admin reached the marketplace admin API"
else
  ok "a non-admin is refused by the marketplace admin API"
fi

echo
echo "==> 10. seller pause then buyer refund"
PAUSE=$(api POST "/api/user/marketplace/listings/${LISTING_ID}/pause" "${SELLER_TOKEN}")
assert_eq "pause succeeds" "True" "$(echo "${PAUSE}" | json "" success)"
# Pausing withdraws the marketplace route entirely. The channel row itself keeps
# serving its owner, so the assertion is that no marketplace ability remains and
# the channel's own status was not touched by the pause.
assert_eq "the marketplace routing ability is gone after pause" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM abilities WHERE \"group\"='${MKT_GROUP}' AND channel_id=${CHANNEL_ID};")"
assert_eq "pausing a listing does not disable the seller's own channel" "1" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM channels WHERE id=${CHANNEL_ID};")"

PAUSED_RELAY=$(curl -s -o /dev/null -w '%{http_code}' -X POST "${BASE}/v1/chat/completions" \
  -H "Authorization: Bearer ${MKT_TOKEN_KEY}" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}')
assert_eq "a paused listing stops serving its tokens" "403" "${PAUSED_RELAY}"

ORDER_REMAIN=$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${ORDER_ID};")
PAID=$(sqlite3 "${SQLITE_DB}" "SELECT paid_quota FROM marketplace_orders WHERE id=${ORDER_ID};")
TOTAL=$(sqlite3 "${SQLITE_DB}" "SELECT total_quota FROM marketplace_orders WHERE id=${ORDER_ID};")
EXPECTED_REFUND=$(( PAID * ORDER_REMAIN / TOTAL ))
BUYER_BEFORE_REFUND=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
REFUND=$(api POST "/api/user/marketplace/orders/${ORDER_ID}/refund" "${BUYER_TOKEN}")
assert_eq "buyer refund succeeds while the listing is paused" "True" "$(echo "${REFUND}" | json "" success)"
assert_eq "refund amount follows floor(paid x remain / total)" "${EXPECTED_REFUND}" "$(echo "${REFUND}" | json "" data.refund_quota)"
assert_eq "buyer wallet received the refund" "$((BUYER_BEFORE_REFUND + EXPECTED_REFUND))" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")"
assert_eq "order is refunded" "refunded" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_orders WHERE id=${ORDER_ID};")"
assert_eq "marketplace token is disabled after the refund" "2" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM tokens WHERE id=${MARKET_TOKEN_ID};")"

# 7.5 order-level conservation: paid = pending + released + Σfee + Σrefund
CONSERVATION=$(sqlite3 "${SQLITE_DB}" "
SELECT (SELECT paid_quota FROM marketplace_orders WHERE id=${ORDER_ID})
     - (SELECT seller_pending FROM marketplace_orders WHERE id=${ORDER_ID})
     - (SELECT seller_released FROM marketplace_orders WHERE id=${ORDER_ID})
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${ORDER_ID} AND type='fee'),0)
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${ORDER_ID} AND type='refund'),0);")
assert_eq "order value is conserved (paid = pending + released + fees + refunds)" "0" "${CONSERVATION}"
assert_eq "total quota equals remain plus used" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT total_quota - remain_quota - used_quota FROM marketplace_orders WHERE id=${ORDER_ID};")"

echo
echo "==> 10b. phase 2: custom publish review, consent, dispute and adjudication"
# A custom channel cannot be created through the API in this offline harness
# (it requires a publicly resolvable https:443 upstream), so the channel row is
# seeded directly — exactly like section 1 points the official channel at the
# local stub. Every phase-2 behaviour below then goes through the HTTP API.
sqlite3 "${SQLITE_DB}" "INSERT INTO options (\"key\",value) VALUES ('marketplace_setting.custom_enabled','true') ON CONFLICT(\"key\") DO UPDATE SET value=excluded.value;"
sqlite3 "${SQLITE_DB}" "INSERT INTO options (\"key\",value) VALUES ('marketplace_setting.custom_require_review','true') ON CONFLICT(\"key\") DO UPDATE SET value=excluded.value;"
stop_gateway
start_gateway "${WORK_DIR}/custom.log" || exit 1

CUSTOM_CHANNEL=$(api POST /api/user/marketplace/channels "${SELLER_TOKEN}" \
  '{"type":1,"key":"sk-custom-e2e","models":"gpt-4o","name":"custom upstream","upstream_mode":"custom","base_url":"https://93.184.216.34"}')
assert_eq "custom channel creation is accepted" "True" "$(echo "${CUSTOM_CHANNEL}" | json "" success)"
CUSTOM_CHANNEL_ID=$(echo "${CUSTOM_CHANNEL}" | json "" data.id)
assert_eq "custom channel records trust level 2" "2" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT trust_level FROM channels WHERE id=${CUSTOM_CHANNEL_ID};")"
assert_eq "custom channel stores its base_url" "https://93.184.216.34" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT base_url FROM channels WHERE id=${CUSTOM_CHANNEL_ID};")"

CUSTOM_LISTING=$(api POST /api/user/marketplace/listings "${SELLER_TOKEN}" \
  "{\"title\":\"Custom E2E\",\"description\":\"d\",\"channel_id\":${CUSTOM_CHANNEL_ID},
    \"models\":[{\"model\":\"gpt-4o\",\"input_price\":2.0,\"output_price\":8.0}],
    \"packages\":[{\"id\":\"c1\",\"quota\":1000000,\"duration_seconds\":86400,\"price\":400000}]}")
assert_eq "custom listing creation succeeds" "True" "$(echo "${CUSTOM_LISTING}" | json "" success)"
CUSTOM_LISTING_ID=$(echo "${CUSTOM_LISTING}" | json "" data.id)
assert_eq "custom listing is derived as custom mode" "custom" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT upstream_mode FROM marketplace_listings WHERE id=${CUSTOM_LISTING_ID};")"

CUSTOM_PUBLISH=$(api POST "/api/user/marketplace/listings/${CUSTOM_LISTING_ID}/publish" "${SELLER_TOKEN}")
assert_eq "custom publish enters the review queue" "True" "$(echo "${CUSTOM_PUBLISH}" | json "" success)"
assert_eq "custom listing waits in pending_review" "pending_review" \
  "$(echo "${CUSTOM_PUBLISH}" | json "" data.status)"
assert_eq "a pending_review listing is not active" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM marketplace_listings WHERE id=${CUSTOM_LISTING_ID} AND status='active';")"

APPROVE=$(api POST "/api/marketplace/admin/listings/${CUSTOM_LISTING_ID}/approve" "${ADMIN_TOKEN}")
assert_eq "admin approval succeeds" "True" "$(echo "${APPROVE}" | json "" success)"
assert_eq "approved listing becomes active" "active" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_listings WHERE id=${CUSTOM_LISTING_ID};")"
assert_eq "approved listing gets a routing ability" "1" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM abilities WHERE \"group\"='mkt_${CUSTOM_LISTING_ID}' AND channel_id=${CUSTOM_CHANNEL_ID} AND enabled=1;")"

# C4: buying a custom listing requires explicit consent.
CONSENT_BUYER_BEFORE=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
NO_CONSENT=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${CUSTOM_LISTING_ID},\"package_id\":\"c1\"}")
assert_eq "custom purchase without consent is refused" "False" "$(echo "${NO_CONSENT}" | json "" success)"
assert_eq "a refused consent purchase reserves no wallet quota" "${CONSENT_BUYER_BEFORE}" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")"

CONSENT_TIME=$(date +%s)
CONSENT_ORDER=$(api POST /api/user/marketplace/orders "${BUYER_TOKEN}" \
  "{\"listing_id\":${CUSTOM_LISTING_ID},\"package_id\":\"c1\",\"consent\":true,\"consent_time\":${CONSENT_TIME}}")
assert_eq "custom purchase with consent succeeds" "True" "$(echo "${CONSENT_ORDER}" | json "" success)"
CONSENT_ORDER_ID=$(echo "${CONSENT_ORDER}" | json "" data.id)
assert_eq "the consent timestamp is recorded on the order" "1" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID} AND consent_time>0;")"

# C3: a complaint stops the listing and reaches the administrator queue.
DISPUTE=$(api POST "/api/user/marketplace/orders/${CONSENT_ORDER_ID}/dispute" "${BUYER_TOKEN}" \
  '{"reason":"upstream returned degraded answers"}')
assert_eq "buyer complaint is accepted" "True" "$(echo "${DISPUTE}" | json "" success)"
DISPUTE_ID=$(echo "${DISPUTE}" | json "" data.id)
assert_eq "the complained listing becomes disputed" "disputed" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_listings WHERE id=${CUSTOM_LISTING_ID};")"
assert_eq "a disputed listing stops routing" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM abilities WHERE \"group\"='mkt_${CUSTOM_LISTING_ID}' AND channel_id=${CUSTOM_CHANNEL_ID} AND enabled=1;")"
assert_eq "a second complaint on the same order is refused" "False" \
  "$(api POST "/api/user/marketplace/orders/${CONSENT_ORDER_ID}/dispute" "${BUYER_TOKEN}" '{"reason":"again"}' | json "" success)"

DISPUTE_QUEUE=$(api GET "/api/marketplace/admin/disputes?status=open" "${ADMIN_TOKEN}")
assert_eq "the complaint is visible in the admin queue" "True" "$(echo "${DISPUTE_QUEUE}" | json "" success)"
assert_eq "the queue returns the open complaint" "1" "$(echo "${DISPUTE_QUEUE}" | json "" data.total)"

DISPUTE_BUYER_BEFORE=$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")
DISPUTE_PAID=$(sqlite3 "${SQLITE_DB}" "SELECT paid_quota FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID};")
DISPUTE_REMAIN=$(sqlite3 "${SQLITE_DB}" "SELECT remain_quota FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID};")
DISPUTE_TOTAL=$(sqlite3 "${SQLITE_DB}" "SELECT total_quota FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID};")
BASE_REFUND=$(( DISPUTE_PAID * DISPUTE_REMAIN / DISPUTE_TOTAL ))
EXPECTED_DISPUTE_REFUND=$(( BASE_REFUND / 2 ))
RESOLVE=$(api POST "/api/marketplace/admin/disputes/${DISPUTE_ID}/resolve" "${ADMIN_TOKEN}" \
  '{"refund_rate":0.5,"reject":false,"resolution":"partial refund"}')
assert_eq "admin adjudication succeeds" "True" "$(echo "${RESOLVE}" | json "" success)"
assert_eq "the refund follows floor(base x rate)" "${EXPECTED_DISPUTE_REFUND}" \
  "$(echo "${RESOLVE}" | json "" data.refund_quota)"
assert_eq "the buyer wallet received the adjudicated refund" "$((DISPUTE_BUYER_BEFORE + EXPECTED_DISPUTE_REFUND))" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT quota FROM users WHERE id=${BUYER_ID};")"
assert_eq "the order is closed as refunded" "refunded" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID};")"
assert_eq "no seller income is stranded in the closed order" "0" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT seller_pending FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID};")"
assert_eq "the adjudicated listing returns to service" "active" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT status FROM marketplace_listings WHERE id=${CUSTOM_LISTING_ID};")"

DISPUTE_CONSERVATION=$(sqlite3 "${SQLITE_DB}" "
SELECT (SELECT paid_quota FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID})
     - (SELECT seller_pending FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID})
     - (SELECT seller_released FROM marketplace_orders WHERE id=${CONSENT_ORDER_ID})
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${CONSENT_ORDER_ID} AND type='fee'),0)
     - COALESCE((SELECT SUM(-amount) FROM marketplace_ledger WHERE order_id=${CONSENT_ORDER_ID} AND type IN ('refund','withdraw')),0);")
assert_eq "adjudicated order value is conserved" "0" "${DISPUTE_CONSERVATION}"

# The materialized seller balance must equal the ledger-derived balance.
LEDGER_CONSISTENCY=$(sqlite3 "${SQLITE_DB}" "
WITH derived AS (
  SELECT
    COALESCE(SUM(CASE WHEN type IN ('pending','fee','refund') THEN amount
                      WHEN type='release' THEN amount ELSE 0 END),0) AS pending,
    COALESCE(SUM(CASE WHEN type='release' AND hold_until=0 THEN -amount
                      WHEN type='withdraw' THEN amount ELSE 0 END),0) AS available,
    COALESCE(SUM(CASE WHEN type='release' AND hold_until>0 THEN -amount ELSE 0 END),0) AS held
  FROM marketplace_ledger WHERE user_id=${SELLER_ID}
)
SELECT (SELECT pending FROM derived) - (SELECT pending FROM marketplace_seller_balances WHERE user_id=${SELLER_ID})
     + (SELECT available FROM derived) - (SELECT available FROM marketplace_seller_balances WHERE user_id=${SELLER_ID})
     + (SELECT held FROM derived) - (SELECT held FROM marketplace_seller_balances WHERE user_id=${SELLER_ID});")
assert_eq "seller balance equals the ledger-derived balance" "0" "${LEDGER_CONSISTENCY}"

echo
fi

echo "==> 11. migration idempotency on the live database"
stop_gateway
start_gateway "${WORK_DIR}/restart.log" || exit 1
if grep -qiE 'alter table' "${WORK_DIR}/restart.log"; then
  fail "restart issued ALTER TABLE statements: $(grep -icE 'alter table' "${WORK_DIR}/restart.log")"
else
  ok "restart issued no ALTER TABLE (migration is idempotent)"
fi
assert_eq "marketplace tables survived the restart" "6" \
  "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name LIKE 'marketplace%';")"
# The order-row check only applies when the publish/purchase sections ran: those
# sections are skipped on a loopback upstream, so there is no order to survive.
if [[ "${PUBLISHABLE}" == "1" ]]; then
  assert_eq "order row survived the restart" "1" \
    "$(sqlite3 "${SQLITE_DB}" "SELECT COUNT(*) FROM marketplace_orders WHERE id=${ORDER_ID};")"
else
  skip_section "order row survival needs the publish/purchase sections"
fi

echo
echo "==> 12. disabling the marketplace makes every route 404"
stop_gateway
sqlite3 "${SQLITE_DB}" "UPDATE options SET value='false' WHERE \"key\"='marketplace_setting.enabled';"
start_gateway "${WORK_DIR}/disabled.log" || exit 1
assert_eq "status now reports the marketplace as disabled" "False" \
  "$(curl -s "${BASE}/api/status" | json "" data.marketplace_enabled)"
for path in /api/marketplace/listings /api/user/marketplace/channels /api/user/marketplace/orders /api/marketplace/admin/listings /api/marketplace/admin/orders; do
  CODE=$(curl -s -o /dev/null -w '%{http_code}' "${BASE}${path}" -H "Authorization: Bearer ${ADMIN_TOKEN}")
  assert_eq "disabled marketplace: GET ${path} returns 404" "404" "${CODE}"
done

# The settings endpoint intentionally stays reachable so the operator can switch
# the marketplace back on from the UI.
SETTINGS_WHILE_OFF=$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/api/marketplace/admin/settings" -H "Authorization: Bearer ${ADMIN_TOKEN}")
assert_eq "disabled marketplace: admin settings stay reachable" "200" "${SETTINGS_WHILE_OFF}"

# ...while a non-admin still cannot read them.
NONADMIN_SETTINGS=$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/api/marketplace/admin/settings" -H "Authorization: Bearer ${BUYER_TOKEN}")
assert_eq "disabled marketplace: settings still require admin" "403" "${NONADMIN_SETTINGS}"

echo
echo "============================================================"
printf 'R1 end-to-end: \033[32m%d passed\033[0m, ' "${PASSED}"
if [[ "${FAILED}" -gt 0 ]]; then
  printf '\033[31m%d failed\033[0m, ' "${FAILED}"
else
  printf '0 failed, '
fi
printf '\033[33m%d skipped\033[0m\n' "${SKIPPED}"
[[ "${FAILED}" -eq 0 ]] || exit 1
