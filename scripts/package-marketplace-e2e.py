#!/usr/bin/env python3
"""Exercise package purchase/accounting only through an already-running gateway.

Upstream is an explicitly simulated OpenAI-compatible service, reached through
public HTTPS with the gateway's normal TLS/DNS/SSRF checks. No SQL fixtures,
provider payments, authentication bypass, or gateway startup are performed.

PACKAGE_E2E_ACCOUNTS must name a private (0600) JSON file containing admin,
seller and buyer objects with username/password/id. PACKAGE_E2E_UPSTREAM_URL
must point to the caller-managed public HTTPS mock. Reusable credentials remain
in memory and are never printed. This intentionally leaves new e2e-* resources
for inspection, stopped/unpublished and refunded at successful completion.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
from decimal import Decimal, ROUND_CEILING, ROUND_HALF_UP
from http.cookiejar import CookieJar
import json
import os
from pathlib import Path
import re
import secrets
import stat
import sys
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urlsplit
from urllib.request import HTTPCookieProcessor, Request, build_opener


MODEL = "package-e2e-chat"


class CheckFailure(Exception):
    """Only explicitly safe descriptions reach stdout/stderr."""


def check(condition, label):
    if not condition:
        raise CheckFailure(label)


def equal(actual, expected, label):
    if actual != expected:
        # Values can include credentials; only numeric mismatches are safe.
        if isinstance(actual, (int, float)) and isinstance(expected, (int, float)):
            raise CheckFailure(f"{label}: expected={expected} actual={actual}")
        raise CheckFailure(label)


def report(label, **numbers):
    check(all(isinstance(v, (int, float, bool)) for v in numbers.values()), "unsafe evidence field")
    suffix = " ".join(f"{key}={value}" for key, value in numbers.items())
    print("PASS " + label + (" " + suffix if suffix else ""), flush=True)


class Client:
    def __init__(self, base, account=None):
        self.base = base.rstrip("/")
        self.account = account
        self.key_read_authenticated = False
        self.access_token = account.get("access_token") if account else None
        self.opener = build_opener(HTTPCookieProcessor(CookieJar()))

    def request(self, method, path, body=None, relay_key=None):
        headers = {"Content-Type": "application/json", "User-Agent": "package-marketplace-e2e/1"}
        token = relay_key or self.access_token
        if token:
            headers["Authorization"] = "Bearer " + token
        if self.account and not relay_key:
            headers["New-Api-User"] = str(self.account["id"])
        data = None if body is None else json.dumps(body).encode()
        request = Request(self.base + path, data=data, method=method, headers=headers)
        try:
            response = self.opener.open(request, timeout=90)
            status, raw = response.status, response.read()
        except HTTPError as error:
            status, raw = error.code, error.read()
        except (URLError, TimeoutError, OSError):
            raise CheckFailure(f"transport failed: {method} {path.split('?')[0]}") from None
        try:
            result = json.loads(raw)
        except (ValueError, UnicodeDecodeError):
            raise CheckFailure(f"non-JSON response: {method} {path.split('?')[0]} HTTP {status}") from None
        return status, result

    def api(self, method, path, body=None):
        status, result = self.request(method, path, body)
        code = result.get("code", "") if isinstance(result, dict) else ""
        safe_code = code if isinstance(code, str) and re.fullmatch(r"[A-Za-z0-9_-]{0,80}", code) else ""
        safe_messages = {
            "Operation failed", "Invalid parameters", "personal provider pricing is unavailable",
            "personal provider pricing is incompatible with its usage schema",
            "Custom upstream seller requirements are not met",
            "Configure personal pricing for every package model", "invalid personal pricing snapshot",
            "invalid frozen request multiplier", "Channel is unavailable",
        }
        message = result.get("message") if isinstance(result, dict) else None
        safe_message = message if isinstance(message, str) and message in safe_messages else "[suppressed]"
        check(status == 200 and isinstance(result, dict) and result.get("success") is True,
              f"API rejected: {method} {path.split('?')[0]} HTTP {status} code={safe_code} message={safe_message}")
        return result.get("data")

    def login(self):
        self.access_token = None
        data = self.api("POST", "/api/user/login", {
            "username": self.account["username"], "password": self.account["password"],
        })
        check(isinstance(data, dict) and isinstance(data.get("access_token"), str),
              "password login requires an unsupported additional challenge")
        self.access_token = data["access_token"]

    def wallet(self):
        return self.api("GET", "/api/user/self")["quota"]

    def order(self, order_id):
        return self.api("GET", f"/api/user/marketplace/orders/{order_id}")

    def plan_action(self, plan_id, action):
        plan = self.api("GET", f"/api/user/plans/{plan_id}")
        self.api("POST", f"/api/user/plans/{plan_id}/{action}", {"expected_version": plan["version"]})
        return self.api("GET", f"/api/user/plans/{plan_id}")


def price(seller, pricing):
    snapshot = seller.api("GET", "/api/user/model_pricing?" + urlencode({"model": MODEL}))
    matches = [row for row in snapshot["entries"] if row["model_name"] == MODEL and not row["provider_key"]]
    version = matches[0]["version"] if matches else snapshot["empty_version"]
    change = {"model_name": MODEL, "provider_key": "", "expected_version": version}
    if pricing is None:
        change["reset"] = True
    else:
        change["pricing"] = pricing
    seller.api("PATCH", "/api/user/model_pricing", {"changes": [change]})


def ledger(seller, order_id):
    entries = []
    page = 1
    while True:
        data = seller.api("GET", f"/api/user/marketplace/ledger?page={page}&page_size=100")
        entries.extend(row for row in data["items"] if row["order_id"] == order_id)
        if page * data.get("page_size", 100) >= data["total"]:
            return entries
        page += 1


def wait_order(buyer, order_id, predicate):
    # Settlement is synchronous before response completion in the current API;
    # bounded condition polling also supports asynchronous persistence caches.
    deadline = time.monotonic() + 10
    while True:
        order = buyer.order(order_id)
        if predicate(order):
            return order
        if time.monotonic() >= deadline:
            raise CheckFailure("order did not reach the expected settlement state")
        time.sleep(0.05)


def relay(buyer, key):
    status, result = buyer.request("POST", "/v1/chat/completions", {
        "model": MODEL, "messages": [{"role": "user", "content": "hi"}],
        "max_tokens": 16, "stream": False,
    }, relay_key=key)
    equal(status, 200, "purchased token relay HTTP 200")
    check(isinstance(result, dict) and result.get("choices"), "mock relay choices missing")
    # Mock usage is an external transport fixture, not an authoritative billable
    # meter for custom upstreams: the server must count custom text locally.
    usage = result.get("usage", {})
    check(usage.get("prompt_tokens", 0) > 0 and usage.get("completion_tokens", 0) > 0,
          "mock must return explicit usage")


def lifecycle(seller, buyer, channel_id, namespace, mode, pricing_kind, unit):
    pricing = None
    expected_charge = 0
    if pricing_kind == "fixed":
        pricing = {"ModelPrice": 0.02}
        expected_charge = int((unit * Decimal("0.02") * Decimal("1.5")).quantize(Decimal(1), rounding=ROUND_HALF_UP))
    elif pricing_kind == "expression":
        pricing = {"billing_setting.billing_expr": 'tier("base", fixed(0.006))'}
        expected_charge = int((unit * Decimal("0.006") * Decimal("1.5")).quantize(Decimal(1), rounding=ROUND_HALF_UP))
    price(seller, pricing)
    body = {
        "expected_version": 0, "title": f"{namespace}-{mode}-{pricing_kind}",
        "description": "Simulated public HTTPS upstream; no paid provider used",
        "channel_id": channel_id, "models": [MODEL], "endpoints": ["chat_completions"],
        "mode": mode, "price_amount": 1.25, "currency": "USD",
        "total_amount": 0, "total_tokens": 0, "custom_seconds": 0,
        "max_requests_per_minute": 0, "max_concurrency": 0,
        "billing_multiplier": 1.5 if mode == "quota" else 1,
    }
    if mode == "quota":
        body.update(total_amount=100_000, custom_seconds=3600)
    elif mode == "tokens":
        body["total_tokens"] = 100_000
    else:
        body.update(custom_seconds=3600, max_requests_per_minute=600, max_concurrency=5)
    plan = seller.api("POST", "/api/user/plans", body)
    plan_id = plan["id"]
    equal(plan["publication_status"], "draft", "new plan must begin as a draft")
    seller.plan_action(plan_id, "publish")
    report("real publication probe accepted", plan_id=plan_id)
    wallet_before = buyer.wallet()
    quote = buyer.api("POST", f"/api/marketplace/plans/{plan_id}/quote", {})
    paid = int((unit * Decimal("1.25")).to_integral_value(rounding=ROUND_CEILING))
    equal(quote["paid_quota"], paid, "exact purchase price conversion")
    purchase = {"plan_id": plan_id, "quote_version": quote["quote_version"], "idempotency_key": namespace + str(plan_id), "consent": True}
    order = buyer.api("POST", "/api/user/marketplace/purchases", purchase)
    order_id, token_id = order["id"], order["token_id"]
    check(token_id > 0, "purchase must provide token metadata")
    check("key" not in order, "purchase response must not reveal a usable token")
    equal(buyer.wallet(), wallet_before - paid, "purchase wallet debit")
    equal(order["listing_id"], 0, "new purchase must not create a legacy listing")
    # Primary password reauthentication immediately before the first key read;
    # subsequent keys use that same fresh session. Current token key-read has no separate
    # server-enforced step-up scope; do not claim or fabricate such enforcement.
    if not buyer.key_read_authenticated:
        buyer.login()
        buyer.key_read_authenticated = True
    key = buyer.api("POST", f"/api/token/{token_id}/key", {})["key"]
    check(isinstance(key, str) and len(key) >= 32 and "*" not in key, "dedicated token key read failed")
    foreign_status, foreign = seller.request("POST", f"/api/token/{token_id}/key", {})
    check(foreign_status != 200 or foreign.get("success") is False, "seller must not read buyer token")
    token = buyer.api("GET", f"/api/token/{token_id}")
    check(token["key"] != key, "token metadata must mask the usable key")
    report("wallet/order/token committed; owner-only key read", plan_id=plan_id, order_id=order_id, paid_quota=paid, wallet_after_purchase=wallet_before-paid)
    relay(buyer, key)
    first = wait_order(buyer, order_id, lambda row: row["used_quota"] == expected_charge if mode == "quota" else row["used_tokens"] > 0 if mode == "tokens" else row["status"] == "active")
    equal(buyer.wallet(), wallet_before - paid, "relay must fund from the order, not wallet")
    if mode == "quota":
        equal(first["remain_quota"], 100_000 - expected_charge, "fixed/expression order charge")
        equal(first["used_quota"], expected_charge, "exact frozen billing units")
        report("exact quota charge from frozen personal pricing", order_id=order_id, first_request_quota=expected_charge)
    elif mode == "tokens":
        equal(first["remaining_tokens"] + first["used_tokens"] + first["reserved_tokens"], 100_000, "token quantity conservation")
        equal(first["reserved_tokens"], 0, "completed request must release token reservation")
        report("custom token mode settled local metering without monetary pricing", order_id=order_id,
               first_request_tokens=first["used_tokens"], remaining_tokens=first["remaining_tokens"])
    else:
        equal(first["total_quota"], 0, "time must not borrow monetary units")
        equal(first["total_tokens"], 0, "time must not borrow token units")
    # Every sold order freezes the contract even when the seller changes its
    # personal pricing afterward. Quantity/time buyers need no personal price.
    price(seller, {"ModelPrice": 0.2})
    stale_status, stale = buyer.request("POST", "/api/user/marketplace/purchases", {
        **purchase, "idempotency_key": namespace + "stale" + str(plan_id),
    })
    equal(stale_status, 409, "personal pricing change must invalidate an unconsumed quote")
    equal(stale.get("code"), "quote_version_conflict", "stale quote contract")
    relay(buyer, key)
    if mode == "quota":
        equal(buyer.order(order_id)["used_quota"], 2 * expected_charge, "old order retains frozen charge after price edit")
    seller.plan_action(plan_id, "unpublish")
    unavailable_status, unavailable = buyer.request("POST", f"/api/marketplace/plans/{plan_id}/quote", {})
    check(unavailable_status != 200 or unavailable.get("success") is False, "unpublished plan must refuse new quotes")
    replayed = buyer.api("POST", "/api/user/marketplace/purchases", purchase)
    equal(replayed["id"], order_id, "unpublished idempotent purchase replays the original order")
    relay(buyer, key)
    if mode == "quota":
        equal(buyer.order(order_id)["used_quota"], 3 * expected_charge, "unpublication must preserve sold service")
    equal(buyer.wallet(), wallet_before - paid, "all relays and purchase replay leave wallet unchanged")
    seller.plan_action(plan_id, "stop")
    blocked_status, _ = buyer.request("POST", "/v1/chat/completions", {
        "model": MODEL, "messages": [{"role": "user", "content": "hi"}], "max_tokens": 16,
    }, relay_key=key)
    equal(blocked_status, 403, "explicit service stop must block existing purchased token")
    stopped = buyer.order(order_id)
    if mode == "quota":
        gross = paid * (3 * expected_charge) // 100_000
    elif mode == "tokens":
        equal(stopped["reserved_tokens"], 0, "tokens must not remain reserved before refund")
        gross = paid * stopped["used_tokens"] // 100_000
    else:
        # Elapsed service is intentionally read at the trusted stop boundary,
        # not guessed from client wall-clock timing or forced with DB writes.
        gross = paid * min(stopped["served_seconds"], 3600) // 3600
    expected_refund = paid - gross
    refund = buyer.api("POST", f"/api/user/marketplace/orders/{order_id}/refund", {})
    equal(refund["refund_quota"], expected_refund, "refund must exactly equal unearned purchase units")
    equal(buyer.wallet(), wallet_before - gross, "wallet conservation after refund")
    closed = buyer.order(order_id)
    equal(closed["status"], "refunded", "order closes after refund")
    rows = ledger(seller, order_id)
    equal(sum(row["amount"] for row in rows), 0, "closed order has no pending seller liability")
    equal(sum(row["amount"] for row in rows if row["type"] == "pending"), paid, "ledger has exactly one purchase credit")
    equal(-sum(row["amount"] for row in rows if row["type"] == "refund"), expected_refund, "ledger refund reconstructs wallet credit")
    release = -sum(row["amount"] for row in rows if row["type"] == "release")
    fees = -sum(row["amount"] for row in rows if row["type"] == "fee")
    equal(release + fees, gross, "seller income plus fees equals realized gross")
    equal(paid, expected_refund + release + fees, "purchase/refund/seller/fee conservation")
    # The buyer endpoint currently rejects an already-closed refund. Repeating
    # it must nevertheless be financially idempotent, never a second credit.
    buyer.request("POST", f"/api/user/marketplace/orders/{order_id}/refund", {})
    equal(buyer.wallet(), wallet_before - gross, "refund replay cannot credit wallet twice")
    equal(len(ledger(seller, order_id)), len(rows), "refund replay cannot append accounting entries")
    report("settlement/frozen-price/unpublish/stop/refund conserved", plan_id=plan_id, order_id=order_id,
           used_quota=stopped["used_quota"], used_tokens=stopped["used_tokens"], served_seconds=stopped["served_seconds"],
           relay_count=3, realized_gross=gross, refund_quota=expected_refund, seller_release=release, fee_quota=fees,
           final_wallet=wallet_before-gross)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--accounts", default=os.environ.get("PACKAGE_E2E_ACCOUNTS"))
    parser.add_argument("--base-url", default=os.environ.get("PACKAGE_E2E_BASE_URL", "http://127.0.0.1:32180"))
    parser.add_argument("--upstream-url", default=os.environ.get("PACKAGE_E2E_UPSTREAM_URL"))
    parser.add_argument("--cases", default="quota-fixed,quota-expression,tokens,time",
                        help="Comma-separated lifecycle cases; restrict only when continuing a documented failed run")
    args = parser.parse_args()
    check(bool(args.accounts and args.upstream_url), "accounts and public HTTPS upstream are required")
    accounts_path = Path(args.accounts)
    equal(stat.S_IMODE(accounts_path.stat().st_mode), 0o600, "credential file must be 0600")
    accounts = json.loads(accounts_path.read_text())
    upstream = urlsplit(args.upstream_url)
    check(upstream.scheme == "https" and upstream.hostname and not upstream.username and not upstream.password
          and not upstream.query and not upstream.fragment,
          "mock upstream must be public HTTPS without URL credentials or query secrets")
    base = urlsplit(args.base_url)
    check(base.scheme == "https" or base.scheme == "http" and base.hostname in ("127.0.0.1", "localhost", "::1"),
          "dashboard credentials require HTTPS except explicit local test gateway")
    namespace = "e2e-" + datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + secrets.token_hex(3)
    print("SIMULATED-UPSTREAM ONLY: real gateway APIs and public HTTPS mock; no paid provider; this script performs no SQL writes.", flush=True)
    print("Preconditions: isolated synthetic accounts/wallets; seller mailbox may be fixture-provisioned, not proof of real email verification.", flush=True)
    print("Token disclosure: immediate password login + existing dedicated session-authorized key-read API; no separate token step-up scope claimed.", flush=True)
    print("Security references: OWASP Authentication and Session Management Cheat Sheets; credentials/keys never logged; ownership checked.", flush=True)
    seller, buyer, admin = (Client(args.base_url, accounts[role]) for role in ("seller", "buyer", "admin"))
    for client in (seller, buyer, admin):
        # Reuse a valid caller-provided session token. A stale stored token
        # gets exactly one primary login, never a retry loop around throttles.
        code, result = client.request("GET", "/api/user/self")
        if code == 401 or not client.access_token:
            client.login()
            client.api("GET", "/api/user/self")
        else:
            check(code == 200 and result.get("success") is True, "provided session authorization failed")
    check(bool(seller.api("GET", "/api/user/self").get("email")),
          "synthetic seller fixture must have a provisioned mailbox before custom package creation")
    status = Client(args.base_url).api("GET", "/api/status")
    unit = Decimal(str(status["quota_per_unit"]))
    settings = admin.api("GET", "/api/marketplace/admin/settings")
    check(settings["enabled"] and settings["purchases_enabled"] and settings["custom_enabled"] and not settings["custom_require_review"],
          "isolated gateway must explicitly enable unreviewed custom test packages")
    # This sanctioned isolated-database capacity setting does not bypass any
    # network or SSRF policy. Retained for parallel browser verification.
    admin.api("PUT", "/api/option/", {"key": "performance_setting.monitor_disk_threshold", "value": "100"})
    report("isolated gateway disk monitoring threshold configured through admin API", disk_threshold=100)
    channel_name = namespace + "-personal-channel"
    seller.api("POST", "/api/user/marketplace/channel/", {
        "mode": "single", "channel": {"type": 1, "key": "sk-simulated-upstream-" + secrets.token_hex(12),
        "name": channel_name, "models": MODEL, "base_url": args.upstream_url.rstrip("/"), "status": 1},
    })
    channels = seller.api("GET", "/api/user/channels?" + urlencode({"keyword": channel_name, "page_size": 100}))
    matches = [row for row in channels["items"] if row["name"] == channel_name]
    equal(len(matches), 1, "new personal channel must be discoverable only by exact unique title")
    channel_id = matches[0]["id"]
    equal(matches[0]["resource_scope"], "personal", "created resource must be personal")
    report("independent personal mock channel created", channel_id=channel_id)
    cases = {"quota-fixed": ("quota", "fixed"), "quota-expression": ("quota", "expression"),
             "tokens": ("tokens", "none"), "time": ("time", "none")}
    requested_cases = args.cases.split(",")
    check(bool(requested_cases) and all(name in cases for name in requested_cases), "unsupported lifecycle case")
    for name in requested_cases:
        mode, kind = cases[name]
        lifecycle(seller, buyer, channel_id, namespace, mode, kind, unit)
    for path, body in (("/api/user/marketplace/listings", {}), ("/api/user/marketplace/orders", {})):
        code, response = buyer.request("POST", path, body)
        equal(code, 410, "legacy writes must be retired")
        equal(response.get("code"), "marketplace_write_retired", "legacy retirement response")
    report("legacy marketplace writes return 410")
    if set(requested_cases) == set(cases):
        print("PASS full HTTP package marketplace lifecycle (four plans; three funding modes; fixed + expression pricing)", flush=True)
    else:
        print("PASS requested HTTP lifecycle subset: " + ",".join(requested_cases), flush=True)


if __name__ == "__main__":
    try:
        main()
    except CheckFailure as error:
        print("FAIL " + str(error), file=sys.stderr, flush=True)
        sys.exit(1)
    except Exception as error:
        # Avoid traceback/request payloads and dependency exception messages,
        # which can embed bearer credentials or upstream response bodies.
        print("FAIL unexpected " + type(error).__name__ + " (details suppressed to protect credentials)", file=sys.stderr, flush=True)
        sys.exit(1)
