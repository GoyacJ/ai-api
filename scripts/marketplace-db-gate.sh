#!/usr/bin/env bash
# Database migration gate for the token marketplace (plan §11.2).
#
# For each supported engine this script proves:
#   1. a fresh database starts twice and the second start issues no ALTER TABLE;
#   2. a database created by the *main* branch binary upgrades cleanly to this
#      branch: sample rows survive, marketplace indexes exist, and the second
#      start on this branch issues no ALTER TABLE;
#   3. a separately configured log database migrates its Log columns too.
#
# SQLite always runs. MySQL and PostgreSQL run when their DSNs are provided
# (TEST_MYSQL_DSN / TEST_POSTGRES_DSN); otherwise they are reported as skipped so
# the gate never silently claims coverage it did not get.
#
# Usage:
#   TEST_MYSQL_DSN='root:pw@tcp(127.0.0.1:3306)/newapi?charset=utf8mb4&parseTime=True&loc=Local' \
#   TEST_POSTGRES_DSN='postgres://root:pw@127.0.0.1:5432/newapi?sslmode=disable' \
#     bash scripts/marketplace-db-gate.sh
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="$(mktemp -d)"
PORT="${MARKETPLACE_DB_GATE_PORT:-3199}"
MAIN_WORKTREE="${MARKETPLACE_MAIN_WORKTREE:-/private/tmp/newapi-main}"
MYSQL_CONTAINER="${MARKETPLACE_MYSQL_CONTAINER:-mkt-mysql}"
PASSED=0
FAILED=0
SKIPPED=0

ok()      { PASSED=$((PASSED + 1)); printf '  \033[32mPASS\033[0m %s\n' "$1"; }
fail()    { FAILED=$((FAILED + 1)); printf '  \033[31mFAIL\033[0m %s\n' "$1"; }
skip()    { SKIPPED=$((SKIPPED + 1)); printf '  \033[33mSKIP\033[0m %s\n' "$1"; }
section() { printf '\n==> %s\n' "$1"; }

cleanup() { stop_server; rm -rf "${WORK_DIR}"; }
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

section "building this branch and the main-branch reference binary"
( cd "${REPO_ROOT}" && GOWORK=off go build -o "${WORK_DIR}/new-api" . ) || { echo "build failed"; exit 1; }
ok "built this branch"
HAVE_MAIN=0
if [[ -d "${MAIN_WORKTREE}" ]]; then
  if ( cd "${MAIN_WORKTREE}" && GOWORK=off go build -o "${WORK_DIR}/new-api-main" . ); then
    ok "built main-branch reference binary"; HAVE_MAIN=1
  else
    fail "could not build the main-branch reference binary"
  fi
else
  fail "main-branch worktree not found at ${MAIN_WORKTREE}"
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
    [[ "${TABLES}" == "5" ]] && ok "all 5 marketplace tables exist (${TABLES})" || fail "expected 5 marketplace tables, got ${TABLES}"
    stop_server
  else
    fail "second fresh SQLite start failed"
  fi
else
  fail "fresh SQLite start failed"
fi

if [[ "${HAVE_MAIN}" == "1" ]]; then
  SQLITE_UP="${WORK_DIR}/sqlite-upgrade.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
  if start_server "${WORK_DIR}/new-api-main" "${WORK_DIR}/sqlite-main.log" "local" "" "${SQLITE_UP}"; then
    ok "main-branch binary created the upgrade database"
    stop_server
    sqlite3 "${WORK_DIR}/sqlite-upgrade.db" <<'SQL'
INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,"group",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at)
VALUES ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000);
INSERT INTO channels (type,key,name,status,models,"group") VALUES (1,'sk-gate','gate',1,'gpt-4o','default');
SQL
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-up-1.log" "local" "" "${SQLITE_UP}"; then
      stop_server
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/sqlite-up-2.log" "local" "" "${SQLITE_UP}"; then
        COUNT=$(alter_count "${WORK_DIR}/sqlite-up-2.log")
        [[ "${COUNT}" == "0" ]] && ok "second upgrade start issued no ALTER TABLE" || fail "second upgrade start issued ${COUNT} ALTER TABLE"
        USERS=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM users WHERE username='gate-user';")
        CHANNELS=$(sqlite3 "${WORK_DIR}/sqlite-upgrade.db" "SELECT COUNT(*) FROM channels WHERE name='gate';")
        [[ "${USERS}" == "1" && "${CHANNELS}" == "1" ]] && ok "sample rows survived the upgrade" || fail "sample rows lost (users=${USERS}, channels=${CHANNELS})"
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
    fail "main-branch binary failed to create the upgrade database"
  fi
fi

# ---------------------------------------------------------------------------
# MySQL
# ---------------------------------------------------------------------------
section "MySQL fresh + upgrade"
if [[ -z "${TEST_MYSQL_DSN:-}" ]]; then
  skip "TEST_MYSQL_DSN is not configured"
else
  MYSQL_HOST=$(echo "${TEST_MYSQL_DSN}" | sed -n 's/.*tcp(\([^:]*\):.*/\1/p')
  MYSQL_PORT=$(echo "${TEST_MYSQL_DSN}" | sed -n 's/.*tcp([^:]*:\([0-9]*\)).*/\1/p')
  MYSQL_USER=$(echo "${TEST_MYSQL_DSN}" | sed -n 's/^\([^:]*\):.*/\1/p')
  MYSQL_PASSWORD=$(echo "${TEST_MYSQL_DSN}" | sed -n 's/^[^:]*:\([^@]*\)@.*/\1/p')
  MYSQL_DB="mktgate_$$"
  mysql_cli() { docker exec -i "${MYSQL_CONTAINER}" mysql -u"${MYSQL_USER}" -p"${MYSQL_PASSWORD}" "$@"; }
  MYSQL_FRESH_DSN="${MYSQL_USER}:${MYSQL_PASSWORD}@tcp(${MYSQL_HOST}:${MYSQL_PORT})/${MYSQL_DB}?charset=utf8mb4&parseTime=True&loc=Local"
  MYSQL_VERSION=$(docker exec "${MYSQL_CONTAINER}" mysql -u"${MYSQL_USER}" -p"${MYSQL_PASSWORD}" -N -B -e "SELECT VERSION();" 2>/dev/null | tr -d '\r')
  echo "  engine: MySQL ${MYSQL_VERSION}"

  mysql_cli -e "DROP DATABASE IF EXISTS ${MYSQL_DB}; CREATE DATABASE ${MYSQL_DB} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;" >/dev/null 2>&1 \
    && ok "created fresh MySQL database" || fail "could not create MySQL database"
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-fresh-1.log" "${MYSQL_FRESH_DSN}"; then
    ok "fresh MySQL database starts"
    stop_server
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-fresh-2.log" "${MYSQL_FRESH_DSN}"; then
      COUNT=$(alter_count "${WORK_DIR}/mysql-fresh-2.log")
      [[ "${COUNT}" == "0" ]] && ok "second fresh MySQL start issued no ALTER TABLE" || fail "second fresh MySQL start issued ${COUNT} ALTER TABLE"
      TABLES=$(mysql_cli -N -B -e "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='${MYSQL_DB}' AND table_name LIKE 'marketplace%';" 2>/dev/null | tr -d '\r')
      [[ "${TABLES}" == "5" ]] && ok "all 5 marketplace tables exist in MySQL (${TABLES})" || fail "expected 5 MySQL marketplace tables, got ${TABLES}"
      stop_server
    else
      fail "second fresh MySQL start failed"
    fi
  else
    fail "fresh MySQL start failed"
  fi

  if [[ "${HAVE_MAIN}" == "1" ]]; then
    mysql_cli -e "DROP DATABASE IF EXISTS ${MYSQL_DB}; CREATE DATABASE ${MYSQL_DB} CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;" >/dev/null 2>&1
    if start_server "${WORK_DIR}/new-api-main" "${WORK_DIR}/mysql-main.log" "${MYSQL_FRESH_DSN}"; then
      ok "main-branch binary created the MySQL upgrade database"
      stop_server
      mysql_cli "${MYSQL_DB}" -e "INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,\`group\`,aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at) VALUES ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000);" >/dev/null 2>&1
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-up-1.log" "${MYSQL_FRESH_DSN}"; then
        stop_server
        if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/mysql-up-2.log" "${MYSQL_FRESH_DSN}"; then
          COUNT=$(alter_count "${WORK_DIR}/mysql-up-2.log")
          [[ "${COUNT}" == "0" ]] && ok "second MySQL upgrade start issued no ALTER TABLE" || fail "second MySQL upgrade start issued ${COUNT} ALTER TABLE"
          USERS=$(mysql_cli -N -B -e "SELECT COUNT(*) FROM ${MYSQL_DB}.users WHERE username='gate-user';" 2>/dev/null | tr -d '\r')
          [[ "${USERS}" == "1" ]] && ok "sample MySQL row survived the upgrade" || fail "sample MySQL row lost (${USERS})"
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
      fail "main-branch binary failed on MySQL"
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
  PG_HOST=$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|.*@\([^:/]*\):.*|\1|p')
  PG_PORT=$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|.*:\([0-9]*\)/.*|\1|p')
  PG_USER=$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|postgres://\([^:]*\):.*|\1|p')
  PG_PASSWORD=$(echo "${TEST_POSTGRES_DSN}" | sed -n 's|postgres://[^:]*:\([^@]*\)@.*|\1|p')
  export PGPASSWORD="${PG_PASSWORD}"
  PG_DB="mktgate_$$"
  PG_LOG_DB="mktgatelog_$$"
  psql_cli() { psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d postgres "$@"; }
  PG_FRESH_DSN="postgres://${PG_USER}:${PG_PASSWORD}@${PG_HOST}:${PG_PORT}/${PG_DB}?sslmode=disable"
  PG_VERSION=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d postgres -tAc "SHOW server_version;" 2>/dev/null)
  echo "  engine: PostgreSQL ${PG_VERSION}"

  psql_cli -c "DROP DATABASE IF EXISTS ${PG_DB};" >/dev/null 2>&1
  psql_cli -c "CREATE DATABASE ${PG_DB};" >/dev/null 2>&1 \
    && ok "created fresh PostgreSQL database" || fail "could not create PostgreSQL database"
  if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-fresh-1.log" "${PG_FRESH_DSN}"; then
    ok "fresh PostgreSQL database starts"
    stop_server
    if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-fresh-2.log" "${PG_FRESH_DSN}"; then
      COUNT=$(alter_count "${WORK_DIR}/pg-fresh-2.log")
      [[ "${COUNT}" == "0" ]] && ok "second fresh PostgreSQL start issued no ALTER TABLE" || fail "second fresh PostgreSQL start issued ${COUNT} ALTER TABLE"
      TABLES=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'marketplace%';" 2>/dev/null)
      [[ "${TABLES}" == "5" ]] && ok "all 5 marketplace tables exist in PostgreSQL (${TABLES})" || fail "expected 5 PostgreSQL marketplace tables, got ${TABLES}"
      stop_server
    else
      fail "second fresh PostgreSQL start failed"
    fi
  else
    fail "fresh PostgreSQL start failed"
  fi

  if [[ "${HAVE_MAIN}" == "1" ]]; then
    psql_cli -c "DROP DATABASE IF EXISTS ${PG_DB};" >/dev/null 2>&1
    psql_cli -c "CREATE DATABASE ${PG_DB};" >/dev/null 2>&1
    if start_server "${WORK_DIR}/new-api-main" "${WORK_DIR}/pg-main.log" "${PG_FRESH_DSN}"; then
      ok "main-branch binary created the PostgreSQL upgrade database"
      stop_server
      psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_DB}" -c "INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,request_count,\"group\",aff_code,aff_count,aff_quota,aff_history,inviter_id,access_token,access_token_created_at,auth_version,created_at,last_login_at) VALUES ('gate-user','x','Gate',1,1,'gate@e2e.local',1000,0,0,'default','GATE1',0,0,0,0,'gate-token',1700000000,1,1700000000,1700000000);" >/dev/null 2>&1
      if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-up-1.log" "${PG_FRESH_DSN}"; then
        stop_server
        if start_server "${WORK_DIR}/new-api" "${WORK_DIR}/pg-up-2.log" "${PG_FRESH_DSN}"; then
          COUNT=$(alter_count "${WORK_DIR}/pg-up-2.log")
          [[ "${COUNT}" == "0" ]] && ok "second PostgreSQL upgrade start issued no ALTER TABLE" || fail "second PostgreSQL upgrade start issued ${COUNT} ALTER TABLE"
          USERS=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM users WHERE username='gate-user';" 2>/dev/null)
          [[ "${USERS}" == "1" ]] && ok "sample PostgreSQL row survived the upgrade" || fail "sample PostgreSQL row lost (${USERS})"
          IDX=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_DB}" -tAc "SELECT COUNT(DISTINCT indexname) FROM pg_indexes WHERE indexname IN ('idx_channels_owner_user_id','idx_tokens_marketplace_order_id','idx_logs_marketplace_order_id');" 2>/dev/null)
          [[ "${IDX}" == "3" ]] && ok "marketplace PostgreSQL indexes exist after upgrade" || fail "expected 3 PostgreSQL marketplace indexes, got ${IDX}"
          stop_server
        else
          fail "second PostgreSQL upgrade start failed"
        fi
      else
        fail "first PostgreSQL upgrade start failed"
      fi
    else
      fail "main-branch binary failed on PostgreSQL"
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
    LOGS=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_LOG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name='logs';" 2>/dev/null)
    [[ "${LOGS}" == "1" ]] && ok "logs table was created in the log database" || fail "logs table missing in the log database (${LOGS})"
    LOGCOL=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_LOG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.columns WHERE table_name='logs' AND column_name='marketplace_order_id';" 2>/dev/null)
    [[ "${LOGCOL}" == "1" ]] && ok "logs.marketplace_order_id exists in the log database" || fail "logs.marketplace_order_id missing (${LOGCOL})"
    MAIN_TABLES=$(psql -h "${PG_HOST}" -p "${PG_PORT}" -U "${PG_USER}" -d "${PG_DB}" -tAc "SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'marketplace%';" 2>/dev/null)
    [[ "${MAIN_TABLES}" == "5" ]] && ok "main database still has its marketplace tables" || fail "main database marketplace tables changed (${MAIN_TABLES})"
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
[[ "${FAILED}" -eq 0 ]] || exit 1
