# Personal model pricing — real database verification

UTC date: 2026-10-16

## Scope

Expanded the existing `TestPersonalModelPricingDatabaseMatrix` in `controller/model_pricing_conversion_endpoints_test.go`. No new test files or copied pricing implementation were added. The fixture restores the model DB, log DB, database type, quota conversion, pricing maps, global config and options after each engine; MySQL/PostgreSQL use independently created databases through `modelManagementDB` / `newAuditTestDatabase`.

## Command

```sh
GOWORK=off \
  TEST_MYSQL_DSN='<loopback dedicated test connection; credential omitted>' \
  TEST_POSTGRES_DSN='<loopback dedicated test connection; credential omitted>' \
  go test -p 1 ./controller \
    -run '^TestPersonalModelPricingDatabaseMatrix$' -count=1 -v
```

Credentials were obtained from `docker inspect` subprocess output in Python memory and passed only in the test subprocess environment. No credential or full connection string was printed or persisted. Dedicated connection databases: `package_pricing_agent`; the fixture created isolated test databases rather than changing application databases.

## Exact runtime engines and result

| Engine | Runtime version from test SQL | Isolated fixture | Result |
| --- | --- | --- | --- |
| SQLite | 3.50.4 | Go test temporary database | PASS, 0.03 s |
| MySQL | 8.4.11 | `newapi_audit_1792134701141987000` | PASS, 0.25 s |
| PostgreSQL | 16.15 (Debian 16.15-1.pgdg13+2), aarch64 | `newapi_audit_1792134701388573000` | PASS, 0.23 s |

All three subtests ran, none skipped. Entire Go command: exit code 0; controller package 1.533 s.

The host `sqlite3` executable reports 3.51.0; that is not the SQLite library used by these Go tests. The table above records the actual `SELECT sqlite_version()` value.

## Verified observable contracts

- Two users may configure the same model independently. Updating/resetting/recreating user 711's price leaves user 712's price and version unchanged.
- Explicit fixed zero is configured and free; an absent model remains unconfigured with version `0`.
- A stale batch version returns HTTP 409 and does not create the other batch member.
- A batch containing an invalid billing mode returns HTTP 400; neither new row creation nor an existing row's pricing/version survives rollback.
- Reset produces a versioned tombstone; stale creation version `0` cannot recreate it (ABA protection).
- Two concurrent writers using one expected version yield exactly one success, one pricing-conflict error, and precisely one version increment.
- Preview and conversion use an explicit zero draft even when the platform option contains a conflicting nonzero price. Neither API changes any Option row or the saved personal pricing/version.
- Frozen effective zero cache pricing does not change when global cache settings change.
- Repeated AutoMigrate retains pricing data and uniqueness; a duplicate exact identity is rejected.
- Case-distinct model identities remain distinct with the MySQL database's utf8mb4_unicode_ci collation.
- Supplied foreign ownership fields and unauthenticated requests are rejected by the personal controller.

## Non-fatal expected/existing log entries

The duplicate-identity assertion deliberately produces SQLite 2067, MySQL 1062 and PostgreSQL 23505. All are asserted failures, not test failures.

The reused `modelManagementDB` calls `InitDB` before its local Option migration; the existing legacy-access-token-deadline initialization logs missing `options` at that point on all fresh engines. The fixture then explicitly migrates Option and verifies it. This pre-existing setup log did not skip or invalidate any personal pricing assertion.

## Follow-up: deterministic SQLite contention classification

The parent rerun exposed an intermittent losing-writer error in the initial concurrency test: `SQLITE_BUSY` was returned as an ordinary database failure rather than `ErrUserModelPricingConflict`. The exact parent failure is preserved in `.agents/evidence/package-marketplace-db-controller-service-20261016T071312Z.log` (lines 78–85).

The existing matrix test now uses a two-reader barrier immediately before the two SQLite UPDATE statements. Both transactions must have read the same pricing version before either writes. This deterministically reproduces deferred-transaction snapshot upgrade contention; there are no sleeps, retry loops or connection-count changes. The parent ran this regression against the unpatched implementation and confirmed RED (exit 1).

Production `UpdateUserModelPricing` now classifies only a real `*github.com/glebarez/go-sqlite.Error` from a SQLite transaction with primary code `SQLITE_BUSY` or `SQLITE_LOCKED` (including extended codes such as `SQLITE_BUSY_SNAPSHOT`) as the existing pricing conflict. Classification occurs only after `DB.Transaction` returns and its rollback has completed. Other dialect, I/O, constraint and context errors remain unchanged. No global DSN, timeout or retry policy was modified.

Deterministic repetition command:

```sh
GOWORK=off go test -p 1 ./controller \
  -run '^TestPersonalModelPricingDatabaseMatrix/sqlite$' -count=10
```

Result: exit 0, all ten repetitions passed, controller package 1.303 s. Each repetition verifies one committed winner, one conflict and a single version increment.

The complete real three-engine command above was then rerun with the patched implementation (no skips):

| Engine | Runtime version | Fresh isolated fixture | Result |
| --- | --- | --- | --- |
| SQLite | 3.50.4 | Go test temporary database | PASS, 0.03 s |
| MySQL | 8.4.11 | `newapi_audit_1792135021956240000` | PASS, 0.22 s |
| PostgreSQL | 16.15 | `newapi_audit_1792135022180885000` | PASS, 0.19 s |

Full command exit 0; controller package 1.425 s. The expected SQLite error 5 is now exercised and classified by the passing test rather than relying on incidental scheduler ordering. The default production SQLite DSN already uses WAL, busy timeout and `BEGIN IMMEDIATE`; this regression also protects supported/custom deferred-transaction DSNs and contention failures without weakening error classification.

## Boundaries

This evidence verifies the personal pricing API/CAS/persistence behavior against real SQLite, MySQL and PostgreSQL and repeated migration of its new table. It does not establish the independent full application latest-release-to-current upgrade gate, older minimum-version engine coverage, or unrelated marketplace financial lifecycle coverage. Those belong to the parent task's broader database gate.
