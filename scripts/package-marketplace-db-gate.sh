#!/usr/bin/env bash
# Isolated real SQLite/MySQL/PostgreSQL gate. Requires Docker, Python 3, Go,
# and an official release binary. No production data is deleted; all artifacts
# and randomly named databases are retained for inspection. Never enable xtrace.
set -euo pipefail
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export PACKAGE_GATE_REPO_ROOT="${REPO_ROOT}"
exec python3 - <<'PY'
import datetime, hashlib, json, os, pathlib, re, socket, sqlite3, subprocess, sys, tempfile, time, urllib.request

root = pathlib.Path(os.environ['PACKAGE_GATE_REPO_ROOT']).resolve()
stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%SZ')
work = pathlib.Path(tempfile.mkdtemp(prefix='package_migration_gate_')).resolve()
evidence = root / '.agents/evidence' / ('package-marketplace-db-' + stamp + '.log')
evidence.parent.mkdir(parents=True, exist_ok=True)
secrets = []
process = None
failures = []

def clean(text):
    for secret in sorted(secrets, key=len, reverse=True):
        if secret:
            text = text.replace(secret, '[REDACTED]')
    return text

def record(text):
    text = clean(str(text))
    with evidence.open('a') as out:
        out.write(text + '\n')
    print(text, flush=True)

def command(args, env=None, cwd=None, label=None):
    record('COMMAND ' + (label or ' '.join(map(str, args))))
    result = subprocess.run(args, cwd=cwd or root, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if result.returncode:
        record(result.stdout)
        raise RuntimeError('command failed exit=' + str(result.returncode))
    return result.stdout.strip()

def inspect(name):
    value = json.loads(subprocess.check_output(['docker', 'inspect', name], text=True))[0]
    environment = dict(pair.split('=', 1) for pair in value['Config']['Env'] if '=' in pair)
    record('CONTAINER ' + name + ' image=' + value['Config']['Image'] + ' image_id=' + value['Image'])
    return environment

mysql_container = os.getenv('PACKAGE_GATE_MYSQL_CONTAINER', 'mkt-mysql')
pg_container = os.getenv('PACKAGE_GATE_POSTGRES_CONTAINER', 'mkt-pg')

try:
    record('UTC ' + stamp + '\nCOMMAND bash scripts/package-marketplace-db-gate.sh\nArtifacts ' + str(work))
    record(command(['go', 'version']))
    record('SQLite Python runtime ' + sqlite3.sqlite_version)
    myenv, pgenv = inspect(mysql_container), inspect(pg_container)
    mypw, pgpw = myenv['MYSQL_ROOT_PASSWORD'], pgenv['POSTGRES_PASSWORD']
    pguser = pgenv.get('POSTGRES_USER', 'postgres')
    secrets.extend([mypw, pgpw])

    def mysql(sql, database=None):
        args = ['docker', 'exec', '-i', '-e', 'MYSQL_PWD=' + mypw, mysql_container, 'mysql', '-uroot', '-N', '-B']
        if database: args.append(database)
        args += ['-e', sql]
        return command(args, label='docker exec ' + mysql_container + ' mysql [credential via environment] ' + (database or '') + ' SQL=' + sql)

    def pg(sql, database='postgres'):
        return command(['docker', 'exec', '-i', '-e', 'PGPASSWORD=' + pgpw, pg_container, 'psql', '-h', '127.0.0.1', '-U', pguser, '-d', database, '-v', 'ON_ERROR_STOP=1', '-At', '-c', sql],
                       label='docker exec ' + pg_container + ' psql [credential via environment] ' + database + ' SQL=' + sql)

    record('MySQL server ' + mysql('SELECT VERSION();'))
    record('PostgreSQL server ' + pg('SHOW server_version;'))
    baseline = pathlib.Path(os.environ.get('MARKETPLACE_BASELINE_BINARY', '/tmp/marketplace-db-baseline-20261016/new-api-macos-v1.0.0-rc.44')).resolve()
    release_url = 'https://api.github.com/repos/QuantumNous/new-api/releases/latest'
    record('COMMAND GET ' + release_url)
    req = urllib.request.Request(release_url, headers={'User-Agent': 'package-marketplace-db-gate'})
    release = json.load(urllib.request.urlopen(req, timeout=30))
    asset = next(a for a in release['assets'] if a['name'] == baseline.name)
    expected = asset['digest'].removeprefix('sha256:')
    actual = hashlib.file_digest(baseline.open('rb'), 'sha256').hexdigest()
    if actual != expected: raise RuntimeError('official release checksum mismatch')
    record('BASELINE version=' + release['tag_name'] + ' SHA256=' + actual + ' source=' + asset['browser_download_url'])
    if not os.access(baseline, os.X_OK): raise RuntimeError('baseline is not executable')

    name = 'package_migration_gate_' + stamp.lower() + '_' + str(os.getpid())
    for suffix in ['matrix', 'fresh', 'upgrade', 'logs']:
        mysql('CREATE DATABASE ' + name + '_' + suffix + ' CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;')
        pg('CREATE DATABASE ' + name + '_' + suffix + ';')

    def dsn(engine, suffix):
        db = name + '_' + suffix
        if engine == 'mysql':
            return 'root:' + mypw + '@tcp(127.0.0.1:' + os.getenv('PACKAGE_GATE_MYSQL_PORT', '53306') + ')/' + db + '?charset=utf8mb4&parseTime=True&loc=Local'
        if engine == 'postgres':
            from urllib.parse import quote
            return 'postgres://' + quote(pguser, safe='') + ':' + quote(pgpw, safe='') + '@127.0.0.1:' + os.getenv('PACKAGE_GATE_POSTGRES_PORT', '55432') + '/' + db + '?sslmode=disable'
        return 'local'

    environment = os.environ.copy()
    environment.update(GOWORK='off', TEST_MYSQL_DSN=dsn('mysql', 'matrix'), TEST_POSTGRES_DSN=dsn('postgres', 'matrix'))
    # Credentials remain local with owner-only permissions for operator reruns.
    dsns = work / 'isolated-dsns.json'
    dsns.touch(mode=0o600)
    dsns.write_text(json.dumps({k: environment[k] for k in ['TEST_MYSQL_DSN', 'TEST_POSTGRES_DSN']}))
    test_filter = os.getenv('PACKAGE_GATE_TEST_FILTER', '^(TestPackagePlan|TestSubscriptionPlanModelIndexIsExactAndIdempotent|TestMarketplaceOrderIdempotencyKeyIndex|TestUpdateChannelStatusColdAndStaleCacheUsePersistedState)')
    record(command(['go', 'test', '-p', '1', './model', '-run', test_filter, '-count=1', '-v'], env=environment,
                   label='GOWORK=off TEST_MYSQL_DSN=[isolated] TEST_POSTGRES_DSN=[isolated] go test -p 1 ./model -run ' + test_filter + ' -count=1 -v'))
    # These suites live outside model. Execute serially because their fixtures
    # intentionally reset tables inside this gate's isolated matrix database.
    for package, test in [('./controller', 'TestPersonalModelPricingDatabaseMatrix'),
                          ('./controller', 'TestOwnedChannelManagementDatabaseMatrix'),
                          ('./controller', 'TestChannelUnfinishedEntitlementCompatibility'),
                          ('./controller', 'TestPackagePurchaseResponsePreservesOwnedTokenMetadata'),
                          ('./controller', 'TestPublicPackagePlansFilterAndPaginateInDatabase'),
                          ('./controller', 'TestUnifiedEntitlementsAndOrdersFilterAndPaginateInDatabase'),
                          ('./service', 'TestMarketplaceSettlementDatabaseMatrix'),
                          ('./service', 'TestPackageMarketplaceDatabaseMatrix')]:
        result = command(['go', 'test', '-p', '1', package, '-run', '^' + test + '$', '-count=1', '-v'], env=environment,
                         label='GOWORK=off TEST_MYSQL_DSN=[isolated] TEST_POSTGRES_DSN=[isolated] go test -p 1 ' + package + ' -run ^' + test + '$ -count=1 -v')
        record(result)
        if '--- PASS: ' + test not in result or '--- SKIP:' in result:
            raise RuntimeError(test + ' did not execute the complete required database matrix')
    binary = work / 'new-api'
    record(command(['go', 'build', '-o', str(binary), '.'], env=environment, label='GOWORK=off go build -o [isolated-work]/new-api .'))
    sock = socket.socket()
    sock.bind(('127.0.0.1', 0))
    port = sock.getsockname()[1]
    sock.close()

    def stop():
        global process
        if process is not None:
            process.terminate()
            try: process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=10)
            process = None

    def start(binpath, engine, suffix, label, separate=False):
        global process
        env = os.environ.copy()
        env.update(SQL_DSN=dsn(engine, suffix), LOG_SQL_DSN=dsn(engine, 'logs') if separate and engine != 'sqlite' else '',
                   SQLITE_PATH=str(work / (suffix + '.db')), DEBUG='true', REDIS_CONN_STRING='', NODE_TYPE='master', SESSION_SECRET='package-gate-local-session', CRYPTO_SECRET='package-gate-local-crypto')
        log = work / (label + '.log')
        record('COMMAND SQL_DSN=[' + engine + ':' + name + '_' + suffix + '] LOG_SQL_DSN=[' + ('isolated logs' if separate else 'shared') + '] DEBUG=true ' + str(binpath) + ' --port ' + str(port))
        with log.open('w') as output:
            process = subprocess.Popen([str(binpath), '--port', str(port)], cwd=work, env=env, stdout=output, stderr=subprocess.STDOUT)
        ready = False
        for _ in range(240):
            if process.poll() is not None: break
            try:
                with urllib.request.urlopen('http://127.0.0.1:' + str(port) + '/api/status', timeout=0.5) as response:
                    ready = response.status == 200
            except Exception: pass
            if ready: break
            time.sleep(0.25)
        stop()
        text = log.read_text(errors='replace')
        # Keep complete sanitized runtime/DDL logs, never rely on silent defaults.
        log.write_text(clean(text))
        if not ready:
            record(text[-18000:])
            raise RuntimeError(label + ' failed startup (full sanitized log ' + str(log) + ')')
        alters = len(re.findall(r'(?im)^.*\bALTER TABLE\b', text))
        if label.endswith('-2') and alters:
            record('\n'.join(line for line in text.splitlines() if 'ALTER TABLE' in line.upper()))
            failures.append(label + ' repeated startup emitted ALTER TABLE count=' + str(alters))
            record('FAIL ' + failures[-1])
        record(('FAIL ' if label.endswith('-2') and alters else 'PASS ') + label + ' ready; ALTER TABLE=' + str(alters) + '; log=' + str(log))

    def query(engine, suffix, sql):
        if engine == 'mysql': return mysql(sql, name + '_' + suffix)
        if engine == 'postgres': return pg(sql, name + '_' + suffix)
        record('COMMAND sqlite3 [' + suffix + '] SQL=' + sql)
        with sqlite3.connect(work / (suffix + '.db')) as db:
            rows = db.execute(sql).fetchall()
            return '\n'.join('\t'.join('' if v is None else str(v) for v in row) for row in rows)

    def execute(engine, suffix, sql):
        if engine != 'sqlite': return query(engine, suffix, sql)
        record('COMMAND sqlite3 [' + suffix + '] SQL=' + sql)
        with sqlite3.connect(work / (suffix + '.db')) as db: db.executescript(sql)

    def indexes(engine, suffix):
        if engine == 'mysql': sql = "SELECT DISTINCT CONCAT(table_name,':',index_name) FROM information_schema.statistics WHERE table_schema='" + name + '_' + suffix + "' ORDER BY 1;"
        elif engine == 'postgres': sql = "SELECT tablename||':'||indexname FROM pg_indexes WHERE schemaname='public' ORDER BY 1;"
        else: sql = "SELECT tbl_name||':'||name FROM sqlite_master WHERE type='index' ORDER BY 1;"
        return set(query(engine, suffix, sql).splitlines())

    def preserved(engine):
        return [query(engine, 'upgrade', sql) for sql in [
            "SELECT username,quota,used_quota FROM users WHERE username='package-gate-user';",
            "SELECT name,models,status FROM channels WHERE id=880001;",
            "SELECT name,remain_quota,used_quota FROM tokens WHERE id=880001;",
            "SELECT title,total_amount,price_amount FROM subscription_plans WHERE id=880001;"]]

    for engine in ['sqlite', 'mysql', 'postgres']:
        start(binary, engine, 'fresh', engine + '-fresh-1')
        start(binary, engine, 'fresh', engine + '-fresh-2')
        start(baseline, engine, 'upgrade', engine + '-baseline')
        key = '`key`' if engine == 'mysql' else '"key"'
        execute(engine, 'upgrade', "INSERT INTO users (username,password,display_name,role,status,quota,used_quota) VALUES ('package-gate-user','not-a-real-password','Gate',1,1,123456,789);" +
                'INSERT INTO channels (id,type,' + key + ",name,status,models) VALUES (880001,1,'not-a-real-upstream-key','package-gate-channel',1,'gate-model');" +
                'INSERT INTO tokens (id,user_id,' + key + ",name,status,remain_quota,used_quota) VALUES (880001,1,'not-a-real-api-token','package-gate-token',1,4321,123);" +
                "INSERT INTO subscription_plans (id,title,total_amount,price_amount) VALUES (880001,'package-gate-platform-plan',2222,1.25);")
        original, old_indexes = preserved(engine), indexes(engine, 'upgrade')
        start(binary, engine, 'upgrade', engine + '-upgrade-1')
        start(binary, engine, 'upgrade', engine + '-upgrade-2')
        assert preserved(engine) == original, engine + ' release data changed'
        assert old_indexes <= indexes(engine, 'upgrade'), engine + ' release indexes disappeared'
        record('PASS ' + engine + ' released data values and all original indexes preserved')
        # A real current legacy listing/order with an outstanding token reserve.
        execute(engine, 'upgrade', "UPDATE channels SET owner_user_id=880002,resource_scope='personal' WHERE id=880001;" +
                "INSERT INTO marketplace_listings (id,seller_id,channel_id,title,upstream_mode,models,packages,status,paused_time) VALUES (880001,880002,880001,'legacy gate','official','[{\"model\":\"gate-model\",\"input_price\":1,\"output_price\":2}]','[{\"id\":\"quota\",\"quota\":5000000,\"duration_seconds\":3600,\"price\":1250000},{\"id\":\"tokens\",\"mode\":\"tokens\",\"total_tokens\":1000,\"price\":500000}]','paused',1700000000);" +
                "INSERT INTO marketplace_orders (id,listing_id,seller_id,buyer_id,token_id,package_snapshot,models_snapshot,mode,total_tokens,remaining_tokens,reserved_tokens,used_tokens,paid_quota,seller_pending,status) VALUES (880001,880001,880002,1,880001,'{\"id\":\"tokens\",\"mode\":\"tokens\",\"total_tokens\":999,\"price\":500000}','[{\"model\":\"gate-model\",\"input_price\":3,\"output_price\":4}]','tokens',999,700,19,280,500000,333333,'active');")
        start(binary, engine, 'upgrade', engine + '-legacy-1')
        start(binary, engine, 'upgrade', engine + '-legacy-2')
        actual = query(engine, 'upgrade', 'SELECT COUNT(*) FROM subscription_plans WHERE legacy_listing_id=880001;')
        assert actual == '2', engine + ' legacy plans missing/duplicated: ' + actual
        assert query(engine, 'upgrade', "SELECT COUNT(*) FROM subscription_plans WHERE legacy_listing_id=880001 AND publication_status='unpublished' AND fulfillment_status='suspended';") == '2'
        assert query(engine, 'upgrade', "SELECT COUNT(*) FROM subscription_plans WHERE legacy_listing_id=880001 AND legacy_package_id='quota' AND legacy_price_quota=1250000 AND price_amount=2.5;") == '1'
        assert query(engine, 'upgrade', 'SELECT COUNT(*) FROM marketplace_orders WHERE id=880001 AND subscription_plan_id>0 AND channel_id=880001 AND listing_id=880001 AND snapshot_version=0 AND total_tokens=999 AND remaining_tokens=700 AND reserved_tokens=19 AND used_tokens=280 AND paid_quota=500000 AND seller_pending=333333;') == '1'
        record('PASS ' + engine + ' current legacy data migrated twice; opaque mapping, paused state, quota-money unit and reserved balances preserved')
    # Shared startup/log migration path: independently configured SQL log stores.
    for engine in ['mysql', 'postgres']:
        start(binary, engine, 'fresh', engine + '-separate-log-1', separate=True)
        start(binary, engine, 'fresh', engine + '-separate-log-2', separate=True)
        assert query(engine, 'logs', 'SELECT COUNT(marketplace_order_id) FROM logs;') == '0'
        record('PASS ' + engine + ' independent log database columns and repeated startup')
    if failures:
        raise RuntimeError('; '.join(failures))
    record('RESULT PASS all required SQLite/MySQL/PostgreSQL focused tests, fresh/repeated startup, official release upgrade and current legacy migration; isolated databases retained')
except Exception as error:
    record('RESULT FAIL ' + str(error))
    sys.exit(1)
finally:
    if process is not None:
        process.terminate()
        try: process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=10)
    record('Evidence ' + str(evidence))
PY
