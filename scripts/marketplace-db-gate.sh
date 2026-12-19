#!/usr/bin/env bash
# Database migration gate for the token marketplace (plan §11.2).
#
# For each supported engine this script proves:
#   1. a fresh database starts twice and the second start issues no ALTER TABLE;
#   2. a database created by the latest released binary upgrades cleanly to
#      this branch: representative application rows survive and the second
#      start on this branch issues no ALTER TABLE;
#   3. a separately configured log database migrates its Log columns too.
#
# All three isolated database engines are required. A skipped engine makes the
# gate fail; this script must never report a partial matrix as a pass.
#
# The Go test matrix must be run SERIALLY (-p 1): several packages read the same
# TEST_MYSQL_DSN / TEST_POSTGRES_DSN database, and running them in parallel lets
# one package's AutoMigrate/DropTable clobber another's schema, producing failures
# that have nothing to do with the code under test.
#
# Usage:
#   TEST_MYSQL_DSN='root:pw@tcp(127.0.0.1:3306)/newapi?charset=utf8mb4&parseTime=True&loc=Local' \
#   TEST_POSTGRES_DSN='postgres://root:pw@127.0.0.1:5432/newapi?sslmode=disable' \
#   MARKETPLACE_BASELINE_BINARY=/path/to/latest-release-binary \
#   MARKETPLACE_BASELINE_VERSION=v1.0.0-rc.44 \
#   MARKETPLACE_BASELINE_SHA256=<verified-release-sha256> \
#     bash scripts/marketplace-db-gate.sh
#
# The baseline binary must be an official latest-release artifact. Its version
# and SHA-256 are required and written to the persistent, sanitized report.
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="$(mktemp -d)"
PORT="${MARKETPLACE_DB_GATE_PORT:-3199}"
BASELINE_BINARY="${MARKETPLACE_BASELINE_BINARY:-}"
BASELINE_VERSION="${MARKETPLACE_BASELINE_VERSION:-}"
BASELINE_SHA256="${MARKETPLACE_BASELINE_SHA256:-}"
MYSQL_CONTAINER="${MARKETPLACE_MYSQL_CONTAINER:-mkt-mysql}"
POSTGRES_CONTAINER="${MARKETPLACE_POSTGRES_CONTAINER:-mkt-pg}"
EVIDENCE_FILE="${MARKETPLACE_DB_EVIDENCE_PATH:-${REPO_ROOT}/.agents/evidence/marketplace-db-gate-$(date -u +%Y%m%dT%H%M%SZ).log}"
PASSED=0
FAILED=0
SKIPPED=0

mkdir -p "$(dirname "${EVIDENCE_FILE}")"
{
  printf 'Marketplace database gate\n'
  printf 'UTC start: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  printf 'Command: bash scripts/marketplace-db-gate.sh\n'
  printf 'Baseline version: %s\n' "${BASELINE_VERSION:-missing}"
  printf 'Baseline SHA-256: %s\n' "${BASELINE_SHA256:-missing}"
  printf 'SQLite: %s\n' "$(sqlite3 --version 2>/dev/null | awk '{print $1}' || true)"
} >"${EVIDENCE_FILE}"

ok()      { PASSED=$((PASSED + 1)); printf '  \033[32mPASS\033[0m %s\n' "$1"; printf 'PASS %s\n' "$1" >>"${EVIDENCE_FILE}"; }
fail()    { FAILED=$((FAILED + 1)); printf '  \033[31mFAIL\033[0m %s\n' "$1"; printf 'FAIL %s\n' "$1" >>"${EVIDENCE_FILE}"; }
skip()    { SKIPPED=$((SKIPPED + 1)); printf '  \033[33mSKIP\033[0m %s\n' "$1"; printf 'SKIP %s\n' "$1" >>"${EVIDENCE_FILE}"; }
section() { printf '\n==> %s\n' "$1"; }

cleanup() {
  stop_server
  if [[ "${KEEP_MARKETPLACE_DB_GATE:-0}" == "1" ]]; then
    printf 'Retained work directory: %s\n' "${WORK_DIR}"
  else
    rm -rf "${WORK_DIR}"
  fi
}
trap cleanup EXIT

stop_server() {
  if [[ -n "${SERVER_PID:-}" ]] && kill -0 "${SERVER_PID}" 2>/dev/null; then
    kill "${SERVER_PID}" 2>/dev/null || true
    wait "${SERVER_PID}" 2>/dev/null || true
  fi
  for _ in $(seq 1 30); do
    curl -sf "http://127.0.0.1:${PORT}/api/status" >/dev/null 2>&1 || break
    sleep 1
  done
}

# start_server <binary> <logfile> <sql_dsn> [log_dsn] [sqlite_path]
start_server() {
  local bin="$1" log="$2" dsn="$3" logdsn="${4:-}" sqlitepath="${5:-}"
  ( cd "${WORK_DIR}" && SQL_DSN="${dsn}" LOG_SQL_DSN="${logdsn}" SQLITE_PATH="${sqlitepath}" \
      exec "${bin}" --port "${PORT}" > "${log}" 2>&1 ) &
  SERVER_PID=$!
  for _ in $(seq 1 90); do
    if curl -sf "http://127.0.0.1:${PORT}/api/status" >/dev/null 2>&1; then return 0; fi
    if ! kill -0 "${SERVER_PID}" 2>/dev/null; then
      echo "server died during startup:"; tail -20 "${log}"; return 1
    fi
    sleep 1
  done
  echo "server did not become ready:"; tail -20 "${log}"; return 1
}

alter_count() { grep -ciE 'alter table' "$1" || true; }

section "building this branch and verifying the latest-release baseline"
( cd "${REPO_ROOT}" && GOWORK=off go build -o "${WORK_DIR}/new-api" . ) || { echo "build failed"; exit 1; }
ok "built this branch"
HAVE_BASELINE=0
if [[ -z "${BASELINE_BINARY}" || ! -x "${BASELINE_BINARY}" || -z "${BASELINE_VERSION}" || -z "${BASELINE_SHA256}" ]]; then
  fail "latest-release baseline binary, version and SHA-256 are required"
else
  ACTUAL_BASELINE_SHA256=$(shasum -a 256 "${BASELINE_BINARY}" | awk '{print $1}')
  if [[ "${ACTUAL_BASELINE_SHA256}" != "${BASELINE_SHA256}" ]]; then
    fail "baseline binary SHA-256 does not match the supplied release checksum"
  else
    cp "${BASELINE_BINARY}" "${WORK_DIR}/new-api-baseline"
    ok "verified baseline ${BASELINE_VERSION} (${ACTUAL_BASELINE_SHA256})"
    HAVE_BASELINE=1
  fi
fi

# ---------------------------------------------------------------------------
# SQLite
# ---------------------------------------------------------------------------
section "SQLite fresh + upgrade"
SQLITE_FRESH="${WORK_DIR}/sqlite-fresh.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-fresh-1.log" "local" "" "${SQLITE_FRESH}"; then
  ok "fresh SQLite database starts"
  stop_server
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-fresh-2.log" "local" "" "${SQLITE_FRESH}"; then
    COUNT=$(alter_count "${WORK_DIR}/sqlite-fresh-2.log")
    [[ "${COUNT}" == "0" ]] && ok "second fresh start issued no ALTER TABLE" || fail "second fresh start issued ${COUNT} ALTER TABLE"
    TABLES=$(sqlite3 "${WORK_DIR}/sqlite-fresh.db" "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name LIKE 'marketplace%';")
    [[ "${TABLES}" == "6" ]] && ok "all 6 marketplace tables exist (${TABLES})" || fail "expected 6 marketplace tables, got ${TABLES}"
    NEWTABLES=$(sqlite3 "${WORK_DIR}/sqlite-fresh.db" "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='marketplace_token_reservations';")
    [[ "${NEWTABLES}" == "1" ]] && ok "token reservation ledger exists" || fail "marketplace_token_reservations missing"
    stop_server
  else
    fail "second fresh SQLite start failed"
  fi
else
  fail "fresh SQLite start failed"
fi

if [[ "${HAVE_BASELINE}" == "1" ]]; then
  SQLITE_UP="${WORK_DIR}/sqlite-upgrade.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
  if start_server "${WORK_DIR}/new-api-baseline" "${WORK_DIR}/sqlite-baseline.log" "local" "" "${SQLITE_UP}"; then
    ok "latest-release baseline created the SQLite upgrade database"
    stop_server
    sqlite3 "${WORK_DIR}/sqlite-upgrade.db" <<'SQL'
INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,"group",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at)
VALUES
 ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000),
 ('gate-seller','x','Seller',1,1,'seller@e2e.local',0,0,0,'default','GATESELL',0,0,0,0,'gate-seller-token',1700000000,1,1700000000,1700000000),
 ('gate-buyer','x','Buyer',1,1,'buyer@e2e.local',100000,0,0,'default','GATEBUY',0,0,0,0,'gate-buyer-token',1700000000,1,1700000000,1700000000);
INSERT INTO channels (type,key,name,status,models,"group") VALUES (1,'sk-gate','gate',1,'gpt-4o','default');
INSERT INTO tokens (user_id,"key",status,name,created_time,accessed_time,expired_time,remain_quota,unlimited_quota,model_limits_enabled,model_limits,"group")
VALUES (1,'gate-buyer-key',1,'Gate key',1700000000,1700000000,1700003600,500,0,1,'gpt-4o','default');
SQL
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-up-1.log" "local" "" "${SQLITE_UP}"; then
      stop_server
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-up-2.log" "local" "" "${SQLITE_UP}"; then
        COUNT=$(alter_count "${WORK_DIR}/sqlite-up-2.log")
        [[ "${COUNT}" == "0" ]] && ok "second upgrade start issued no ALTER TABLE" || fail "second upgrade start issued ${COUNT} ALTER TABLE"
        USERS=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM users WHERE username='gate-user';")
        CHANNELS=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM channels WHERE name='gate';")
        [[ "${USERS}" == "1" && "${CHANNELS}" == "1" ]] && ok "sample rows survived the upgrade" || fail "sample rows lost (users=${USERS}, channels=${CHANNELS})"
        TOKENROW=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT remain_quota || '/' || name FROM tokens WHERE \"key\"='gate-buyer-key';")
        [[ "${TOKENROW}" == "500/Gate key" ]] && ok "legacy token row survived the upgrade (${TOKENROW})" || fail "legacy token changed by migration: ${TOKENROW}"
        NEWCOL=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM pragma_table_info('marketplace_orders') WHERE name IN ('endpoints_snapshot','accrual_stopped_at','accrual_resumed_at');")
        [[ "${NEWCOL}" == "3" ]] && ok "new order columns were added by the upgrade" || fail "expected 3 new order columns, got ${NEWCOL}"
        IDX=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_channels_owner_user_id','idx_tokens_marketplace_order_id','idx_logs_marketplace_order_id');")
        [[ "${IDX}" == "3" ]] && ok "marketplace indexes exist after upgrade" || fail "expected 3 marketplace indexes, got ${IDX}"
        stop_server
      else
        fail "second upgrade SQLite start failed"
      fi
    else
      fail "first upgrade SQLite start failed"
    fi
  else
    fail "latest-release baseline failed to create the SQLite upgrade database"
  fi
fi

# ---------------------------------------------------------------------------
# MySQL
# ---------------------------------------------------------------------------
section "MySQL fresh + upgrade"
if [[ -z "${TEST_MYSQL_DSN:-}" ]]; then
  skip "TEST_MYSQL_DSN is not configured"
else
  MYSQL_HOST="${MARKETPLACE_MYSQL_HOST:-$(echo "${TEST_MYSQL_DSN}" | sed -n 's/.*tcp(\([^:]*\):.*/\1/p')}"
  MYSQL_PORT="${MARKETPLACE_MYSQL_PORT:-$(echo "${TEST_MYSQL_DSN}" | sed -n 's/.*tcp([^:]*:\([0-9]*\)).*/\1/p')}"
  MYSQL_USER="${MARKETPLACE_MYSQL_USER:-$(echo "${TEST_MYSQL_DSN}" | sed -n 's/^\([^:]*\):.*/\1/p')}"
  MYSQL_PASSWORD="${MARKETPLACE_MYSQL_PASSWORD:-$(echo "${TEST_MYSQL_DSN}" | sed -n 's/^[^:]*:\([^@]*\)@.*/\1/p')}"
  MYSQL_DB="mktgate_$$"
  mysql_cli() { docker exec -i "${MYSQL_CONTAINER}" mysql -u"${MYSQL_USER}" -p"${MYSQL_PASSWORD}" "$@"; }
  MYSQL_FRESH_DSN="${MYSQL_USER}:${MYSQL_PASSWORD}@tcp(${MYSQL_HOST}:${MYSQL_PORT})/${MYSQL_DB}?charset=utf8mb4&parseTime=True&loc=Local"
  MYSQL_VERSION=$(docker exec "${MYSQL_CONTAINER}" mysql -u"${MYSQL_USER}" -p"${MYSQL_PASSWORD}" -N -B -e "SELECT VERSION();" 2>/dev/null | tr -d '\r')
  echo "  engine: MySQL ${MYSQL_VERSION}"
  printf 'MySQL: %s\n' "${MYSQL_VERSION}" >>"${EVIDENCE_FILE}"

  mysql_cli -e "DROP DATABASE IF EXISTS ${MYSQL_DB}; CREATE DATABASE ${MYSQL_DB} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;" >/dev/null 2>&1 \
    && ok "created fresh MySQL database" || fail "could not create MySQL database"
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-fresh-1.log" "${MYSQL_FRESH_DSN}"; then
    ok "fresh MySQL database starts"
    stop_server
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-fresh-2.log" "${MYSQL_FRESH_DSN}"; then
      COUNT=$(alter_count "${WORK_DIR}/mysql-fresh-2.log")
      [[ "${COUNT}" == "0" ]] && ok "second fresh MySQL start issued no ALTER TABLE" || fail "second fresh MySQL start issued ${COUNT} ALTER TABLE"
      TABLES=$(mysql_cli -N -B -e "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='${MYSQL_DB}' AND table_name LIKE 'marketplace%';" 2>/dev/null | tr -d '\r')
      [[ "${TABLES}" == "6" ]] && ok "all 6 marketplace tables exist in MySQL (${TABLES})" || fail "expected 6 MySQL marketplace tables, got ${TABLES}"
      stop_server
    else
      fail "second fresh MySQL start failed"
    fi
  else
    fail "fresh MySQL start failed"
  fi

  if [[ "${HAVE_BASELINE}" == "1" ]]; then
    mysql_cli -e "DROP DATABASE IF EXISTS ${MYSQL_DB}; CREATE DATABASE ${MYSQL_DB} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;" >/dev/null 2>&1
    if start_server "${WORK_DIR}/new-api-baseline" "${WORK_DIR}/mysql-baseline.log" "${MYSQL_FRESH_DSN}"; then
      ok "latest-release baseline created the MySQL upgrade database"
      stop_server
      mysql_cli "${MYSQL_DB}" -e "INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,\`group\`,aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at) VALUES ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000);
        INSERT INTO channels (type,\`key\`,name,status,models,\`group\`) VALUES (1,'sk-gate','gate',1,'gpt-4o','default');
        INSERT INTO tokens (user_id,\`key\`,status,name,created_time,accessed_time,expired_time,remain_quota,unlimited_quota,model_limits_enabled,model_limits,\`group\`) VALUES (1,'gate-buyer-key',1,'Gate key',1700000000,1700000000,1700003600,500,0,1,'gpt-4o','default');" >/dev/null 2>&1
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-up-1.log" "${MYSQL_FRESH_DSN}"; then
        stop_server
        if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-up-2.log" "${MYSQL_FRESH_DSN}"; then
          COUNT=$(alter_count "${WORK_DIR}/mysql-up-2.log")
          [[ "${COUNT}" == "0" ]] && ok "second MySQL upgrade start issued no ALTER TABLE" || fail "second MySQL upgrade start issued ${COUNT} ALTER TABLE"
          USERS=$(mysql_cli -N -B -e "SELECT COUNT(*) FROM ${MYSQL_DB}.users WHERE username='gate-user';" 2>/dev/null | tr -d '\r')
          [[ "${USERS}" == "1" ]] && ok "sample MySQL row survived the upgrade" || fail "sample MySQL row lost (${USERS})"
          TOKENROW=$(mysql_cli -N -B -e "SELECT CONCAT(remain_quota,'/',name) FROM ${MYSQL_DB}.tokens WHERE \`key\`='gate-buyer-key';" 2>/dev/null | tr -d '\r')
          [[ "${TOKENROW}" == "500/Gate key" ]] && ok "legacy MySQL token row survived the upgrade (${TOKENROW})" || fail "legacy MySQL token changed: ${TOKENROW}"
          IDX=$(mysql_cli -N -B -e "SELECT COUNT(DISTINCT index_name) FROM information_schema.statistics WHERE table_schema='${MYSQL_DB}' AND index_name IN ('idx_channels_owner_user_id','idx_tokens_marketplace_order_id','idx_logs_marketplace_order_id');" 2>/dev/null | tr -d '\r')
          [[ "${IDX}" == "3" ]] && ok "marketplace MySQL indexes exist after upgrade" || fail "expected 3 MySQL marketplace indexes, got ${IDX}"
          stop_server
        else
          fail "second MySQL upgrade start failed"
        fi
      else
        fail "first MySQL upgrade start failed"
      fi
    else
      fail "latest-release baseline failed on MySQL"
    fi
  fi
  mysql_cli -e "DROP DATABASE IF EXISTS ${MYSQL_DB};" >/dev/null 2>&1 || true
fi

# ---------------------------------------------------------------------------
# PostgreSQL (also used for the separate log-database check)
# ---------------------------------------------------------------------------
section "PostgreSQL fresh + upgrade"
if [[ -z "${TEST_POSTGRES_DSN:-}" ]]; then
  skip "TEST_POSTGRES_DSN is not configured"
else
  PG_HOST="${MARKETPLACE_POSTGRES_HOST:-$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|.*@\([^:/]*\):.*|\1|p')}"
  PG_PORT="${MARKETPLACE_POSTGRES_PORT:-$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|.*:\([0-9]*\)/.*|\1|p')}"
  PG_USER="${MARKETPLACE_POSTGRES_USER:-$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|postgres://\([^:]*\):.*|\1|p')}"
  PG_PASSWORD="${MARKETPLACE_POSTGRES_PASSWORD:-$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|postgres://[^:]*:\([^@]*\)@.*|\1|p')}"
  export PGPASSWORD="${PG_PASSWORD}"
  PG_DB="mktgate_$$"
  PG_LOG_DB="mktgatelog_$$"
  psql_cli() {
    local database="postgres"
    if [[ "${1:-}" == "-d" ]]; then database="$2"; shift 2; fi
    docker exec -i -e "PGPASSWORD=${PG_PASSWORD}" "${POSTGRES_CONTAINER}" \
      psql -h 127.0.0.1 -p 5432 -U "${PG_USER}" -d "${database}" "$@"
  }
  PG_FRESH_DSN="postgres://${PG_USER}:${PG_PASSWORD}@${PG_HOST}:${PG_PORT}/${PG_DB}?sslmode=disable"
  PG_VERSION=$(psql_cli -d postgres -tAc "SHOW server_version;" 2>/dev/null)
  echo "  engine: PostgreSQL ${PG_VERSION}"
  printf 'PostgreSQL: %s\n' "${PG_VERSION}" >>"${EVIDENCE_FILE}"

  psql_cli -c "DROP DATABASE IF EXISTS ${PG_DB};" >/dev/null 2>&1
  psql_cli -c "CREATE DATABASE ${PG_DB};" >/dev/null 2>&1 \
    && ok "created fresh PostgreSQL database" || fail "could not create PostgreSQL database"
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-fresh-1.log" "${PG_FRESH_DSN}"; then
    ok "fresh PostgreSQL database starts"
    stop_server
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-fresh-2.log" "${PG_FRESH_DSN}"; then
      COUNT=$(alter_count "${WORK_DIR}/pg-fresh-2.log")
      [[ "${COUNT}" == "0" ]] && ok "second fresh PostgreSQL start issued no ALTER TABLE" || fail "second fresh PostgreSQL start issued ${COUNT} ALTER TABLE"
      TABLES=$(psql_cli -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'marketplace%';" 2>/dev/null)
      [[ "${TABLES}" == "6" ]] && ok "all 6 marketplace tables exist in PostgreSQL (${TABLES})" || fail "expected 6 PostgreSQL marketplace tables, got ${TABLES}"
      stop_server
    else
      fail "second fresh PostgreSQL start failed"
    fi
  else
    fail "fresh PostgreSQL start failed"
  fi

  if [[ "${HAVE_BASELINE}" == "1" ]]; then
    psql_cli -c "DROP DATABASE IF EXISTS ${PG_DB};" >/dev/null 2>&1
    psql_cli -c "CREATE DATABASE ${PG_DB};" >/dev/null 2>&1
    if start_server "${WORK_DIR}/new-api-baseline" "${WORK_DIR}/pg-baseline.log" "${PG_FRESH_DSN}"; then
      ok "latest-release baseline created the PostgreSQL upgrade database"
      stop_server
      psql_cli -d "${PG_DB}" -c "INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,\"group\",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at) VALUES ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000);
      INSERT INTO channels (type,key,name,status,models,\"group\") VALUES (1,'sk-gate','gate',1,'gpt-4o','default');
      INSERT INTO tokens (user_id,\"key\",status,name,created_time,accessed_time,expired_time,remain_quota,unlimited_quota,model_limits_enabled,model_limits,\"group\") VALUES (1,'gate-buyer-key',1,'Gate key',1700000000,1700000000,1700003600,500,false,true,'gpt-4o','default');" >/dev/null 2>&1
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-up-1.log" "${PG_FRESH_DSN}"; then
        stop_server
        if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-up-2.log" "${PG_FRESH_DSN}"; then
          COUNT=$(alter_count "${WORK_DIR}/pg-up-2.log")
          [[ "${COUNT}" == "0" ]] && ok "second PostgreSQL upgrade start issued no ALTER TABLE" || fail "second PostgreSQL upgrade start issued ${COUNT} ALTER TABLE"
          USERS=$(psql_cli -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM users WHERE username='gate-user';" 2>/dev/null)
          [[ "${USERS}" == "1" ]] && ok "sample PostgreSQL row survived the upgrade" || fail "sample PostgreSQL row lost (${USERS})"
          TOKENROW=$(psql_cli -d "${PG_DB}" -tAc "SELECT remain_quota||'/'||name FROM tokens WHERE \"key\"='gate-buyer-key';" 2>/dev/null)
          [[ "${TOKENROW}" == "500/Gate key" ]] && ok "legacy PostgreSQL token row survived the upgrade (${TOKENROW})" || fail "legacy PostgreSQL token changed: ${TOKENROW}"
          IDX=$(psql_cli -d "${PG_DB}" -tAc "SELECT COUNT(DISTINCT indexname) FROM pg_indexes WHERE indexname IN ('idx_channels_owner_user_id','idx_tokens_marketplace_order_id','idx_logs_marketplace_order_id');" 2>/dev/null)
          [[ "${IDX}" == "3" ]] && ok "marketplace PostgreSQL indexes exist after upgrade" || fail "expected 3 PostgreSQL marketplace indexes, got ${IDX}"
          stop_server
        else
          fail "second PostgreSQL upgrade start failed"
        fi
      else
        fail "first PostgreSQL upgrade start failed"
      fi
    else
      fail "latest-release baseline failed on PostgreSQL"
    fi
  fi

  section "PostgreSQL separate log database"
  psql_cli -c "DROP DATABASE IF EXISTS ${PG_LOG_DB};" >/dev/null 2>&1
  psql_cli -c "CREATE DATABASE ${PG_LOG_DB};" >/dev/null 2>&1 \
    && ok "created the separate log database" || fail "could not create the log database"
  PG_LOG_DSN="postgres://${PG_USER}:${PG_PASSWORD}@${PG_HOST}:${PG_PORT}/${PG_LOG_DB}?sslmode=disable"
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-log.log" "${PG_FRESH_DSN}" "${PG_LOG_DSN}"; then
    ok "gateway starts with a separate log database"
    stop_server
    LOGS=$(psql_cli -d "${PG_LOG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name='logs';" 2>/dev/null)
    [[ "${LOGS}" == "1" ]] && ok "logs table was created in the log database" || fail "logs table missing in the log database (${LOGS})"
    LOGCOL=$(psql_cli -d "${PG_LOG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='logs' AND column_name='marketplace_order_id';" 2>/dev/null)
    [[ "${LOGCOL}" == "1" ]] && ok "logs.marketplace_order_id exists in the log database" || fail "logs.marketplace_order_id missing (${LOGCOL})"
    MAIN_TABLES=$(psql_cli -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'marketplace%';" 2>/dev/null)
    [[ "${MAIN_TABLES}" == "6" ]] && ok "main database still has its marketplace tables" || fail "main database marketplace tables changed (${MAIN_TABLES})"
  else
    fail "gateway failed to start with a separate log database"
  fi
  psql_cli -c "DROP DATABASE IF EXISTS ${PG_DB};" >/dev/null 2>&1 || true
  psql_cli -c "DROP DATABASE IF EXISTS ${PG_LOG_DB};" >/dev/null 2>&1 || true
fi

echo
echo "============================================================"
printf 'database gate: \033[32m%d passed\033[0m, ' "${PASSED}"
if [[ "${FAILED}" -gt 0 ]]; then printf '\033[31m%d failed\033[0m, ' "${FAILED}"; else printf '0 failed, '; fi
printf '\033[33m%d skipped\033[0m\n' "${SKIPPED}"
printf 'Evidence: %s\n' "${EVIDENCE_FILE}"
printf 'UTC finish: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >>"${EVIDENCE_FILE}"
printf 'Counts: passed=%d failed=%d skipped=%d\n' "${PASSED}" "${FAILED}" "${SKIPPED}" >>"${EVIDENCE_FILE}"
[[ "${FAILED}" -eq 0 && "${SKIPPED}" -eq 0 ]] || exit 1
