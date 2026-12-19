#!/usr/bin/env python3
"""Exercise one marketplace time order through two gateway processes.

Reads SQL_DSN and REDIS_CONN_STRING from the environment or the repository's
ignored .env file. PostgreSQL work is confined to a temporary schema; Redis
keys use a unique order ID and are removed at the end.
"""

from __future__ import annotations

import json
import os
import re
import secrets
import shutil
import socket
import ssl
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, unquote, urlencode, urlsplit, urlunsplit
from urllib.request import Request, urlopen


ROOT = Path(__file__).resolve().parents[1]


def config_values() -> dict[str, str]:
    values: dict[str, str] = {}
    env_file = ROOT / ".env"
    if env_file.exists():
        for raw in env_file.read_text(encoding="utf-8").splitlines():
            line = raw.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, value = line.split("=", 1)
            values[key.strip()] = value.strip().strip("\"'")
    for key in ("SQL_DSN", "REDIS_CONN_STRING"):
        if os.environ.get(key):
            values[key] = os.environ[key]
    if not values.get("SQL_DSN", "").startswith(("postgres://", "postgresql://")):
        raise RuntimeError("SQL_DSN must point to PostgreSQL")
    if not values.get("REDIS_CONN_STRING", "").startswith(("redis://", "rediss://")):
        raise RuntimeError("REDIS_CONN_STRING must point to Redis")
    return values


def postgres_parts(dsn: str) -> tuple[list[str], dict[str, str]]:
    parsed = urlsplit(dsn)
    query = parse_qs(parsed.query)
    command = [
        "psql", "-X", "-q", "-v", "ON_ERROR_STOP=1", "-At",
        "-h", parsed.hostname or "localhost",
        "-p", str(parsed.port or 5432),
        "-U", unquote(parsed.username or ""),
        "-d", unquote(parsed.path.lstrip("/")),
    ]
    env = os.environ.copy()
    if parsed.password:
        env["PGPASSWORD"] = unquote(parsed.password)
    for source, target in (
        ("sslmode", "PGSSLMODE"),
        ("sslrootcert", "PGSSLROOTCERT"),
        ("sslcert", "PGSSLCERT"),
        ("sslkey", "PGSSLKEY"),
    ):
        if source in query:
            env[target] = query[source][0]
    return command, env


def sql_literal(value: str) -> str:
    return "'" + value.replace("'", "''") + "'"


def run_sql(
    command: list[str], env: dict[str, str], statement: str, schema: str | None = None
) -> str:
    child_env = env.copy()
    if schema:
        child_env["PGOPTIONS"] = f"-c search_path={schema}"
    result = subprocess.run(
        command + ["-c", statement],
        env=child_env,
        capture_output=True,
        text=True,
        timeout=60,
    )
    if result.returncode:
        detail = result.stderr.strip().splitlines()
        raise RuntimeError(
            "PostgreSQL test-schema operation failed: "
            + (detail[-1] if detail else "unknown SQL error")
        )
    return result.stdout.strip()


def read_resp(sock: socket.socket):
    prefix = sock.recv(1)
    if not prefix:
        raise RuntimeError("Redis closed the test connection")
    line = bytearray()
    while not line.endswith(b"\r\n"):
        chunk = sock.recv(1)
        if not chunk:
            raise RuntimeError("Redis closed the test connection")
        line.extend(chunk)
    payload = bytes(line[:-2])
    if prefix == b"+":
        return payload.decode()
    if prefix == b"-":
        raise RuntimeError("Redis command failed")
    if prefix == b":":
        return int(payload)
    if prefix == b"$":
        length = int(payload)
        if length < 0:
            return None
        value = bytearray()
        while len(value) < length + 2:
            value.extend(sock.recv(length + 2 - len(value)))
        return bytes(value[:-2])
    if prefix == b"*":
        return [read_resp(sock) for _ in range(int(payload))]
    raise RuntimeError("Unexpected Redis response")


def redis_connection(redis_url: str) -> socket.socket:
    parsed = urlsplit(redis_url)
    sock = socket.create_connection(
        (parsed.hostname or "localhost", parsed.port or (6380 if parsed.scheme == "rediss" else 6379)),
        timeout=5,
    )
    sock.settimeout(5)
    if parsed.scheme == "rediss":
        sock = ssl.create_default_context().wrap_socket(
            sock, server_hostname=parsed.hostname
        )
    if parsed.password:
        if parsed.username and unquote(parsed.username) != "default":
            redis_command(sock, "AUTH", unquote(parsed.username), unquote(parsed.password))
        else:
            redis_command(sock, "AUTH", unquote(parsed.password))
    database = parsed.path.strip("/")
    if database and database != "0":
        redis_command(sock, "SELECT", database)
    if redis_command(sock, "PING") != "PONG":
        raise RuntimeError("Configured Redis did not answer PING")
    return sock


def redis_command(sock: socket.socket, *parts: str):
    encoded = bytearray(f"*{len(parts)}\r\n".encode())
    for part in parts:
        value = part.encode()
        encoded.extend(f"${len(value)}\r\n".encode())
        encoded.extend(value + b"\r\n")
    sock.sendall(encoded)
    return read_resp(sock)


def free_port() -> int:
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def service_order_lease_ttl_seconds() -> int:
    source = (ROOT / "service/marketplace_order_limit.go").read_text(encoding="utf-8")
    match = re.search(r"const OrderLeaseTTL = (\d+) \* time\.Minute", source)
    if not match:
        raise RuntimeError("could not read OrderLeaseTTL from the service source")
    return int(match.group(1)) * 60


def wait_status(base_url: str, process: subprocess.Popen, log_path: Path) -> None:
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"gateway exited during startup ({log_path.name})")
        try:
            with urlopen(base_url + "/api/status", timeout=2) as response:
                if response.status == 200:
                    return
        except (OSError, URLError):
            time.sleep(0.25)
    raise RuntimeError(f"gateway startup timed out ({log_path.name})")


def stop_process(process: subprocess.Popen | None) -> None:
    if process is None or process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


def post_json(url: str, token: str, payload: dict, timeout: float = 15):
    request = Request(
        url,
        data=json.dumps(payload).encode(),
        headers={
            "Authorization": f"Bearer {token}",
            "Content-Type": "application/json",
        },
        method="POST",
    )
    try:
        with urlopen(request, timeout=timeout) as response:
            return response.status, json.loads(response.read())
    except HTTPError as error:
        return error.code, json.loads(error.read() or b"{}")


class SlowUpstream(BaseHTTPRequestHandler):
    arrived = threading.Event()
    guard = threading.Lock()
    request_count = 0
    delay_seconds = 3

    def do_POST(self):
        self.rfile_read()
        with type(self).guard:
            type(self).request_count += 1
            type(self).arrived.set()
        time.sleep(type(self).delay_seconds)
        body = json.dumps({
            "id": "chatcmpl-multigateway-e2e",
            "object": "chat.completion",
            "model": "gpt-4o",
            "choices": [{
                "index": 0,
                "message": {"role": "assistant", "content": "ok"},
                "finish_reason": "stop",
            }],
            "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
        }).encode()
        try:
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError):
            # The crash-recovery case intentionally kills a gateway while it is
            # waiting for this upstream response, so the client socket is gone.
            pass

    def rfile_read(self):
        length = int(self.headers.get("Content-Length") or 0)
        self.rfile.read(length)

    def log_message(self, *_args):
        pass


def main() -> None:
    values = config_values()
    command, pg_env = postgres_parts(values["SQL_DSN"])
    redis_url = values["REDIS_CONN_STRING"]
    redis_probe = redis_connection(redis_url)
    redis_info = redis_command(redis_probe, "INFO", "server").decode(errors="replace")
    redis_probe.close()
    redis_version = next(
        (line.split(":", 1)[1] for line in redis_info.splitlines()
         if line.startswith("redis_version:")),
        "unknown",
    )

    schema = "codex_mkt_g3_" + secrets.token_hex(6)
    schema_created = False
    order_id: int | None = None
    redis_cleanup: socket.socket | None = None
    processes: list[subprocess.Popen] = []
    upstream: ThreadingHTTPServer | None = None
    temp_dir = Path(tempfile.mkdtemp(prefix="marketplace-multigateway-"))
    try:
        run_sql(command, pg_env, f'CREATE SCHEMA "{schema}"')
        schema_created = True
        if run_sql(command, pg_env, "SELECT current_schema()", schema) != schema:
            raise RuntimeError("PostgreSQL search_path did not isolate the test schema")
        postgres_version = run_sql(
            command, pg_env, "SELECT current_setting('server_version')", schema
        )

        parsed_dsn = urlsplit(values["SQL_DSN"])
        query = parse_qs(parsed_dsn.query)
        query["search_path"] = [schema]
        test_dsn = urlunsplit((
            parsed_dsn.scheme,
            parsed_dsn.netloc,
            parsed_dsn.path,
            urlencode(query, doseq=True),
            parsed_dsn.fragment,
        ))
        app_env = os.environ.copy()
        app_env.update({
            "SQL_DSN": test_dsn,
            "LOG_SQL_DSN": "",
            "REDIS_CONN_STRING": redis_url,
            "MEMORY_CACHE_ENABLED": "true",
            "GIN_MODE": "release",
        })
        binary = temp_dir / "new-api"
        build = subprocess.run(
            ["go", "build", "-o", str(binary), "."],
            cwd=ROOT,
            env={**os.environ, "GOWORK": "off"},
            capture_output=True,
            text=True,
            timeout=180,
        )
        if build.returncode:
            raise RuntimeError("gateway build failed")

        migration_port = free_port()
        migration_log = temp_dir / "migration.log"
        with migration_log.open("wb") as output:
            migration = subprocess.Popen(
                [str(binary), "--port", str(migration_port)],
                cwd=temp_dir,
                env=app_env,
                stdout=output,
                stderr=subprocess.STDOUT,
            )
        processes.append(migration)
        wait_status(f"http://127.0.0.1:{migration_port}", migration, migration_log)
        stop_process(migration)
        processes.remove(migration)

        now = int(time.time())
        upstream = ThreadingHTTPServer(("127.0.0.1", 0), SlowUpstream)
        upstream_port = upstream.server_address[1]
        threading.Thread(target=upstream.serve_forever, daemon=True).start()
        admin_token = "g3admin_" + secrets.token_hex(8)
        seller_token = "g3seller_" + secrets.token_hex(8)
        buyer_token = "g3buyer_" + secrets.token_hex(8)
        user_sql = """
        INSERT INTO users (username,password,display_name,role,status,email,quota,used_quota,
          request_count,"group",aff_code,aff_count,aff_quota,aff_history,inviter_id,
          access_token,access_token_created_at,auth_version,created_at,last_login_at)
        VALUES
          ('mkt-g3-admin','x','G3 Admin',100,1,'g3-admin@example.invalid',10000000,0,0,'default','G3ADMIN',0,0,0,0,{admin}, {now},1,{now},{now}),
          ('mkt-g3-seller','x','G3 Seller',1,1,'g3-seller@example.invalid',0,0,0,'default','G3SELLER',0,0,0,0,{seller}, {now},1,{now},{now}),
          ('mkt-g3-buyer','x','G3 Buyer',1,1,'g3-buyer@example.invalid',10000000,0,0,'default','G3BUYER',0,0,0,0,{buyer}, {now},1,{now},{now});
        INSERT INTO options ("key",value) VALUES
          ('marketplace_setting.enabled','true'),
          ('marketplace_setting.fee_rate','0.1'),
          ('ModelRatio','{{"gpt-4o":1}}'),
          ('GroupRatio','{{"default":1}}');
        """.format(
            admin=sql_literal(admin_token), seller=sql_literal(seller_token),
            buyer=sql_literal(buyer_token), now=now,
        )
        run_sql(command, pg_env, user_sql, schema)
        buyer_db_id = int(run_sql(
            command, pg_env,
            "SELECT id FROM users WHERE username='mkt-g3-buyer'", schema,
        ))
        seller_db_id = int(run_sql(
            command, pg_env,
            "SELECT id FROM users WHERE username='mkt-g3-seller'", schema,
        ))
        channel_base = f"http://127.0.0.1:{upstream_port}"
        channel_id = int(run_sql(command, pg_env, f"""
          INSERT INTO channels (type,key,status,name,created_time,base_url,models,"group",
            owner_user_id,trust_level,channel_info)
          VALUES (1,'sk-e2e-local-stub',1,'marketplace-g3',{now},
            {sql_literal(channel_base)},'gpt-4o','default',0,0,'{{}}')
          RETURNING id
        """, schema))
        model_snapshot = json.dumps([{"model": "gpt-4o", "input_price": 0, "output_price": 0}])
        package = [{
            "id": "time-g3", "mode": "time", "duration_seconds": 3600,
            "price": 10000, "max_requests_per_minute": 60, "max_concurrency": 1,
        }]
        listing_id = int(run_sql(command, pg_env, f"""
          INSERT INTO marketplace_listings (seller_id,channel_id,title,description,upstream_mode,
            models,packages,endpoints,status,fee_rate,paused_time,stats,created_time,updated_time)
          VALUES ({seller_db_id},{channel_id},'G3 test listing','isolated','official',
            {sql_literal(model_snapshot)},{sql_literal(json.dumps(package))},
            {sql_literal(json.dumps(['chat_completions']))},'active',0.1,0,'{{}}',{now},{now})
          RETURNING id
        """, schema))
        run_sql(command, pg_env, f"""
          INSERT INTO abilities ("group",model,channel_id,enabled,priority,weight)
          VALUES ('mkt_{listing_id}','gpt-4o',{channel_id},true,0,0);
          SELECT setval(pg_get_serial_sequence('marketplace_orders','id'),
            {1_500_000_000 + secrets.randbelow(600_000_000)},false);
        """, schema)

        # Start both application processes against the same isolated PostgreSQL schema and Redis.
        bases: list[str] = []
        for label in ("gateway-a", "gateway-b"):
            port = free_port()
            base = f"http://127.0.0.1:{port}"
            log_path = temp_dir / f"{label}.log"
            output = log_path.open("wb")
            process = subprocess.Popen(
                [str(binary), "--port", str(port)], cwd=temp_dir, env=app_env,
                stdout=output, stderr=subprocess.STDOUT,
            )
            processes.append(process)
            wait_status(base, process, log_path)
            bases.append(base)

        def restart_gateway(index: int, log_name: str) -> None:
            stop_process(processes[index])
            port = urlsplit(bases[index]).port
            log_path = temp_dir / log_name
            with log_path.open("wb") as output:
                process = subprocess.Popen(
                    [str(binary), "--port", str(port)], cwd=temp_dir,
                    env=app_env, stdout=output, stderr=subprocess.STDOUT,
                )
            processes[index] = process
            wait_status(bases[index], process, log_path)

        if not all("Redis is enabled" in path.read_text(errors="replace") for path in
                   (temp_dir / "gateway-a.log", temp_dir / "gateway-b.log")):
            raise RuntimeError("both gateways must report Redis enabled")

        status, purchase = post_json(
            bases[0] + "/api/user/marketplace/orders", buyer_token,
            {"listing_id": listing_id, "package_id": "time-g3"},
        )
        if status != 200 or not purchase.get("success"):
            raise RuntimeError(
                "time package purchase failed in isolated schema: "
                + json.dumps({"http_status": status, "response": purchase})
            )
        order_id = int(purchase["data"]["id"])
        token_id = int(purchase["data"]["token_id"])
        market_key = run_sql(command, pg_env,
                             f"SELECT key FROM tokens WHERE id={token_id}", schema)
        if not market_key:
            raise RuntimeError("marketplace token was not persisted")

        payload = {"model": "gpt-4o", "messages": [{"role": "user", "content": "hi"}]}
        first_result: dict[str, object] = {}

        def first_relay() -> None:
            first_result["result"] = post_json(
                bases[0] + "/v1/chat/completions", market_key, payload, timeout=20
            )

        first_thread = threading.Thread(target=first_relay)
        first_thread.start()
        if not SlowUpstream.arrived.wait(10):
            raise RuntimeError("gateway A did not reach the controlled upstream")
        second_status, _ = post_json(
            bases[1] + "/v1/chat/completions", market_key, payload, timeout=10
        )
        first_thread.join(timeout=20)
        if first_thread.is_alive():
            raise RuntimeError("gateway A relay did not finish")
        first_status, first_body = first_result["result"]
        if first_status != 200 or "choices" not in first_body:
            raise RuntimeError("gateway A relay did not return a completion")
        if second_status != 429:
            raise RuntimeError("gateway B did not enforce the shared concurrency limit")
        if SlowUpstream.request_count != 1:
            raise RuntimeError("the refused gateway B request reached the upstream")

        lease_key = f"marketplace:order:{order_id}:conc"
        held_slots = 1
        release_deadline = time.monotonic() + 2
        while held_slots and time.monotonic() < release_deadline:
            lease_probe = redis_connection(redis_url)
            held_slots = redis_command(lease_probe, "ZCARD", lease_key)
            lease_probe.close()
            if held_slots:
                time.sleep(0.05)
        if held_slots != 0:
            raise RuntimeError("gateway A response completed without releasing its Redis slot")

        third_status, third_body = post_json(
            bases[1] + "/v1/chat/completions", market_key, payload, timeout=20
        )
        if third_status != 200 or "choices" not in third_body:
            raise RuntimeError(
                "gateway B could not relay after gateway A released the slot: "
                + json.dumps({
                    "http_status": third_status,
                    "response": third_body,
                    "redis_slots_after_first_response": held_slots,
                })
            )
        if SlowUpstream.request_count != 2:
            raise RuntimeError("the expected successful retries did not reach the upstream")
        release_deadline = time.monotonic() + 2
        while time.monotonic() < release_deadline:
            lease_probe = redis_connection(redis_url)
            held_slots = redis_command(lease_probe, "ZCARD", lease_key)
            lease_probe.close()
            if held_slots == 0:
                break
            time.sleep(0.05)
        if held_slots != 0:
            raise RuntimeError("gateway B's completed relay did not release its Redis slot")

        # A hard gateway crash must leave the Redis lease in place until its
        # deadline, then let the other instance reclaim it and relay successfully.
        crash_lease_payload = {"model": "gpt-4o", "messages": [{"role": "user", "content": "crash lease"}]}
        SlowUpstream.delay_seconds = service_order_lease_ttl_seconds()
        SlowUpstream.arrived.clear()
        crash_relay_result: dict[str, object] = {}

        def crash_relay() -> None:
            try:
                crash_relay_result["result"] = post_json(
                    bases[0] + "/v1/chat/completions", market_key,
                    crash_lease_payload, timeout=service_order_lease_ttl_seconds() + 30,
                )
            except Exception as error:
                crash_relay_result["error"] = type(error).__name__

        crash_relay_thread = threading.Thread(target=crash_relay)
        crash_relay_thread.start()
        arrived = SlowUpstream.arrived.wait(10)
        if not arrived or SlowUpstream.request_count != 3:
            stop_process(processes[0])
            raise RuntimeError(
                "gateway A did not reach the upstream for the crashed-lease scenario: "
                + json.dumps({
                    "upstream_arrived": arrived,
                    "upstream_hits": SlowUpstream.request_count,
                    "gateway_alive": processes[0].poll() is None,
                    "relay_result": crash_relay_result,
                })
            )
        processes[0].kill()
        processes[0].wait(timeout=10)
        crash_relay_thread.join(timeout=10)
        if crash_relay_thread.is_alive():
            raise RuntimeError("the client did not observe gateway A's hard crash")

        blocked_status, _ = post_json(
            bases[1] + "/v1/chat/completions", market_key, crash_lease_payload, timeout=10
        )
        if blocked_status != 429 or SlowUpstream.request_count != 3:
            raise RuntimeError("gateway B bypassed the crashed gateway's still-live Redis lease")

        lease_probe_deadline = time.monotonic() + service_order_lease_ttl_seconds() + 20
        lease_expired = False
        while time.monotonic() < lease_probe_deadline:
            lease_probe = redis_connection(redis_url)
            members = redis_command(lease_probe, "ZRANGE", lease_key, "0", "-1", "WITHSCORES")
            lease_probe.close()
            if not members or float(members[-1]) <= time.time() * 1000:
                lease_expired = True
                break
            remaining = (float(members[-1]) - time.time() * 1000) / 1000
            time.sleep(min(max(remaining, 0.1), 10))
        if not lease_expired:
            raise RuntimeError("the crashed gateway's Redis lease did not expire within its TTL")

        SlowUpstream.delay_seconds = 3
        recovered_status, recovered_body = post_json(
            bases[1] + "/v1/chat/completions", market_key, crash_lease_payload, timeout=20
        )
        if recovered_status != 200 or "choices" not in recovered_body:
            raise RuntimeError("gateway B did not relay after reclaiming the expired crash lease")
        if SlowUpstream.request_count != 4:
            raise RuntimeError("crash recovery relay did not reach the controlled upstream exactly once")

        # Verify pause and resume against a process whose channel cache is rebuilt
        # at startup. Pausing must be enforced immediately by the shared database
        # even while another gateway has cached the former active route. Resuming
        # while that gateway is running with a paused snapshot must fail closed;
        # only a process restart that rebuilds the cache from the active listing
        # should restore the marketplace route.
        market_group = f"mkt_{listing_id}"
        run_sql(command, pg_env, f"""
          UPDATE marketplace_listings SET status='paused' WHERE id={listing_id};
          DELETE FROM abilities WHERE channel_id={channel_id} AND "group"={sql_literal(market_group)};
        """, schema)
        restart_gateway(1, "gateway-b-paused-cache.log")
        SlowUpstream.delay_seconds = 0
        hits_before_pause = SlowUpstream.request_count
        paused_status, _ = post_json(
            bases[1] + "/v1/chat/completions", market_key, payload, timeout=10
        )
        if paused_status == 200 or SlowUpstream.request_count != hits_before_pause:
            raise RuntimeError("a paused listing remained usable through the restarted gateway")

        run_sql(command, pg_env, f"""
          UPDATE marketplace_listings SET status='active' WHERE id={listing_id};
          INSERT INTO abilities ("group",model,channel_id,enabled,priority,weight)
          VALUES ({sql_literal(market_group)},'gpt-4o',{channel_id},true,0,0);
        """, schema)
        stale_cache_status, _ = post_json(
            bases[1] + "/v1/chat/completions", market_key, payload, timeout=10
        )
        if stale_cache_status == 200 or SlowUpstream.request_count != hits_before_pause:
            raise RuntimeError("a gateway with a paused cache snapshot did not fail closed after resume")

        restart_gateway(1, "gateway-b-resumed-cache.log")
        resumed_status, resumed_body = post_json(
            bases[1] + "/v1/chat/completions", market_key, payload, timeout=20
        )
        if resumed_status != 200 or "choices" not in resumed_body:
            raise RuntimeError("a process restart did not restore the resumed marketplace route")
        if SlowUpstream.request_count != hits_before_pause + 1:
            raise RuntimeError("the resumed route did not reach the upstream exactly once")

        # Gateway A was intentionally killed above; restart it so the following
        # purchase-interruption cases still exercise two independent processes.
        gateway_a_port = urlsplit(bases[0]).port
        gateway_a_log = temp_dir / "gateway-a-restarted.log"
        with gateway_a_log.open("wb") as output:
            restarted_gateway_a = subprocess.Popen(
                [str(binary), "--port", str(gateway_a_port)], cwd=temp_dir,
                env=app_env, stdout=output, stderr=subprocess.STDOUT,
            )
        processes[0] = restarted_gateway_a
        wait_status(bases[0], restarted_gateway_a, gateway_a_log)

        # Exercise a hard process exit after the wallet UPDATE has executed inside
        # the purchase transaction but before the order INSERT can finish. The
        # PostgreSQL trigger gives the parent a deterministic point to SIGKILL the
        # gateway while its transaction is open.
        crash_key = "g2-crash-" + secrets.token_hex(12)
        crash_trigger = "codex_mkt_g2_crash_" + secrets.token_hex(6)
        trigger_fn = crash_trigger + "_fn"
        wallet_before = int(run_sql(
            command, pg_env,
            "SELECT quota FROM users WHERE username='mkt-g3-buyer'", schema,
        ))
        order_count_before = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM marketplace_orders WHERE buyer_id={buyer_db_id}", schema,
        ))
        token_count_before = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM tokens WHERE user_id={buyer_db_id} AND marketplace_order_id > 0", schema,
        ))
        ledger_count_before = int(run_sql(
            command, pg_env, "SELECT count(*) FROM marketplace_ledger", schema,
        ))
        seller_pending_before = int(run_sql(
            command, pg_env,
          f"SELECT COALESCE(pending,0) FROM marketplace_seller_balances WHERE user_id={seller_db_id}", schema,
        ))
        function_sql = f'''CREATE FUNCTION "{trigger_fn}"() RETURNS trigger
          LANGUAGE plpgsql AS $body$
          BEGIN
            IF NEW.idempotency_key = {sql_literal(crash_key)} THEN
              PERFORM pg_sleep(30);
            END IF;
            RETURN NEW;
          END;
          $body$;
          CREATE TRIGGER "{crash_trigger}" BEFORE INSERT ON marketplace_orders
          FOR EACH ROW EXECUTE FUNCTION "{trigger_fn}"();'''
        run_sql(command, pg_env, function_sql, schema)

        interrupted_request: dict[str, object] = {}

        def interrupted_purchase() -> None:
            try:
                interrupted_request["result"] = post_json(
                    bases[0] + "/api/user/marketplace/orders", buyer_token,
                    {
                        "listing_id": listing_id,
                        "package_id": "time-g3",
                        "idempotency_key": crash_key,
                    }, timeout=40,
                )
            except Exception as error:
                interrupted_request["error"] = type(error).__name__

        purchase_thread = threading.Thread(target=interrupted_purchase)
        purchase_thread.start()
        transaction_waiting = False
        wait_deadline = time.monotonic() + 10
        while time.monotonic() < wait_deadline:
            waiting = int(run_sql(command, pg_env, """
              SELECT count(*) FROM pg_stat_activity
              WHERE datname=current_database() AND state='active'
                AND wait_event='PgSleep' AND query ILIKE '%marketplace_orders%'
            """, schema))
            if waiting:
                transaction_waiting = True
                break
            time.sleep(0.1)
        if not transaction_waiting:
            stop_process(processes[0])
            raise RuntimeError("purchase did not reach the injected mid-transaction interruption point")
        processes[0].kill()
        processes[0].wait(timeout=10)
        purchase_thread.join(timeout=10)
        if purchase_thread.is_alive():
            raise RuntimeError("interrupted purchase request did not close after gateway exit")

        run_sql(command, pg_env, f'DROP TRIGGER "{crash_trigger}" ON marketplace_orders', schema)
        run_sql(command, pg_env, f'DROP FUNCTION "{trigger_fn}"()', schema)
        wallet_after = int(run_sql(
            command, pg_env,
            "SELECT quota FROM users WHERE username='mkt-g3-buyer'", schema,
        ))
        order_count_after = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM marketplace_orders WHERE buyer_id={buyer_db_id}", schema,
        ))
        token_count_after = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM tokens WHERE user_id={buyer_db_id} AND marketplace_order_id > 0", schema,
        ))
        ledger_count_after = int(run_sql(
            command, pg_env, "SELECT count(*) FROM marketplace_ledger", schema,
        ))
        seller_pending_after = int(run_sql(
            command, pg_env,
            f"SELECT COALESCE(pending,0) FROM marketplace_seller_balances WHERE user_id={seller_db_id}", schema,
        ))
        if (wallet_after, order_count_after, token_count_after, ledger_count_after,
                seller_pending_after) != (wallet_before, order_count_before, token_count_before,
                                           ledger_count_before, seller_pending_before):
            raise RuntimeError("hard gateway exit left a partial purchase debit, order, token, or ledger")

        retry_status, retry_body = post_json(
            bases[1] + "/api/user/marketplace/orders", buyer_token,
            {
                "listing_id": listing_id,
                "package_id": "time-g3",
                "idempotency_key": crash_key,
            },
        )
        replay_status, replay_body = post_json(
            bases[1] + "/api/user/marketplace/orders", buyer_token,
            {
                "listing_id": listing_id,
                "package_id": "time-g3",
                "idempotency_key": crash_key,
            },
        )
        if (retry_status != 200 or replay_status != 200 or
                not retry_body.get("success") or not replay_body.get("success") or
                retry_body["data"]["id"] != replay_body["data"]["id"]):
            raise RuntimeError("same-key retry after process rollback did not create and replay one order")
        if int(run_sql(command, pg_env,
                       "SELECT quota FROM users WHERE username='mkt-g3-buyer'", schema)) != wallet_before - 10000:
            raise RuntimeError("same-key retry did not debit the wallet exactly once")
        if int(run_sql(command, pg_env,
                       f"SELECT count(*) FROM marketplace_orders WHERE buyer_id={buyer_db_id} AND idempotency_key={sql_literal(crash_key)}",
                       schema)) != 1:
            raise RuntimeError("same-key retry did not leave exactly one purchase order")

        # Repeat the interruption at the last purchase write: the ledger row,
        # order and token have been inserted, and the seller balance update is
        # held inside a trigger immediately before it can finish.
        late_crash_key = "g2-late-crash-" + secrets.token_hex(12)
        late_trigger = "codex_mkt_g2_late_" + secrets.token_hex(6)
        late_trigger_fn = late_trigger + "_fn"
        late_wallet_before = int(run_sql(
            command, pg_env,
            "SELECT quota FROM users WHERE username='mkt-g3-buyer'", schema,
        ))
        late_order_count_before = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM marketplace_orders WHERE buyer_id={buyer_db_id}", schema,
        ))
        late_token_count_before = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM tokens WHERE user_id={buyer_db_id} AND marketplace_order_id > 0", schema,
        ))
        late_ledger_count_before = int(run_sql(
            command, pg_env, "SELECT count(*) FROM marketplace_ledger", schema,
        ))
        late_seller_pending_before = int(run_sql(
            command, pg_env,
            f"SELECT COALESCE(pending,0) FROM marketplace_seller_balances WHERE user_id={seller_db_id}", schema,
        ))
        late_trigger_sql = f'''CREATE FUNCTION "{late_trigger_fn}"() RETURNS trigger
          LANGUAGE plpgsql AS $body$
          BEGIN
            IF NEW.user_id = {seller_db_id}
              AND NEW.pending = {late_seller_pending_before + 10000} THEN
              PERFORM pg_sleep(30);
            END IF;
            RETURN NEW;
          END;
          $body$;
          CREATE TRIGGER "{late_trigger}" BEFORE UPDATE OF pending ON marketplace_seller_balances
          FOR EACH ROW EXECUTE FUNCTION "{late_trigger_fn}"();'''
        run_sql(command, pg_env, late_trigger_sql, schema)

        late_interrupted_request: dict[str, object] = {}

        def interrupted_late_purchase() -> None:
            try:
                late_interrupted_request["result"] = post_json(
                    bases[1] + "/api/user/marketplace/orders", buyer_token,
                    {
                        "listing_id": listing_id,
                        "package_id": "time-g3",
                        "idempotency_key": late_crash_key,
                    }, timeout=40,
                )
            except Exception as error:
                late_interrupted_request["error"] = type(error).__name__

        late_purchase_thread = threading.Thread(target=interrupted_late_purchase)
        late_purchase_thread.start()
        late_transaction_waiting = False
        late_wait_deadline = time.monotonic() + 10
        while time.monotonic() < late_wait_deadline:
            waiting = int(run_sql(command, pg_env, """
              SELECT count(*) FROM pg_stat_activity
              WHERE datname=current_database() AND state='active'
                AND wait_event='PgSleep' AND query ILIKE '%marketplace_seller_balances%'
            """, schema))
            if waiting:
                late_transaction_waiting = True
                break
            time.sleep(0.1)
        if not late_transaction_waiting:
            stop_process(processes[1])
            raise RuntimeError("purchase did not reach the injected seller-ledger interruption point")
        processes[1].kill()
        processes[1].wait(timeout=10)
        late_purchase_thread.join(timeout=10)
        if late_purchase_thread.is_alive():
            raise RuntimeError("late interrupted purchase did not close after gateway exit")

        run_sql(command, pg_env, f'DROP TRIGGER "{late_trigger}" ON marketplace_seller_balances', schema)
        run_sql(command, pg_env, f'DROP FUNCTION "{late_trigger_fn}"()', schema)
        late_wallet_after = int(run_sql(
            command, pg_env,
            "SELECT quota FROM users WHERE username='mkt-g3-buyer'", schema,
        ))
        late_order_count_after = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM marketplace_orders WHERE buyer_id={buyer_db_id}", schema,
        ))
        late_token_count_after = int(run_sql(
            command, pg_env,
            f"SELECT count(*) FROM tokens WHERE user_id={buyer_db_id} AND marketplace_order_id > 0", schema,
        ))
        late_ledger_count_after = int(run_sql(
            command, pg_env, "SELECT count(*) FROM marketplace_ledger", schema,
        ))
        late_seller_pending_after = int(run_sql(
            command, pg_env,
            f"SELECT COALESCE(pending,0) FROM marketplace_seller_balances WHERE user_id={seller_db_id}", schema,
        ))
        if (late_wallet_after, late_order_count_after, late_token_count_after,
                late_ledger_count_after, late_seller_pending_after) != (
                late_wallet_before, late_order_count_before, late_token_count_before,
                late_ledger_count_before, late_seller_pending_before):
            raise RuntimeError("late hard exit left wallet, order, token, or seller ledger partially committed")

        redis_cleanup = redis_connection(redis_url)
        deleted = redis_command(
            redis_cleanup, "DEL",
            f"marketplace:order:{order_id}:conc",
            f"marketplace:order:{order_id}:rate",
        )
        redis_cleanup.close()
        redis_cleanup = None
        print(f"PASS: PostgreSQL {postgres_version} isolated-schema migration; Redis {redis_version}")
        print("PASS: both gateway processes connected to the configured shared Redis")
        print("PASS: two gateway processes purchased and relayed one time order")
        print("PASS: gateway B received HTTP 429 while gateway A held the order's only slot")
        print("PASS: the refused request did not reach the upstream; the Redis slot was released and gateway B relayed")
        print("PASS: SIGKILL left gateway A's lease enforced; gateway B relayed only after the lease TTL expired")
        print("PASS: a paused listing was denied across gateways; a stale paused cache failed closed after resume; restart restored the route")
        print("PASS: SIGKILL after wallet debit but before order creation rolled back the purchase transaction")
        print("PASS: retrying the interrupted idempotency key created one order and a second retry replayed it without a second debit")
        print("PASS: SIGKILL after order, token, and ledger writes but before seller-balance update rolled all purchase rows and wallet debit back")
        print(f"CLEANUP: removed {deleted} Redis key(s) for the unique synthetic order")
        print("CLEANUP: temporary PostgreSQL schema and gateway processes removed")
    finally:
        for process in reversed(processes):
            stop_process(process)
        if upstream:
            upstream.shutdown()
            upstream.server_close()
        if redis_cleanup:
            redis_cleanup.close()
        if order_id is not None:
            try:
                cleanup_client = redis_connection(redis_url)
                redis_command(
                    cleanup_client, "DEL",
                    f"marketplace:order:{order_id}:conc",
                    f"marketplace:order:{order_id}:rate",
                )
                cleanup_client.close()
            except Exception:
                pass
        if schema_created:
            run_sql(command, pg_env, f'DROP SCHEMA "{schema}" CASCADE')
        shutil.rmtree(temp_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
