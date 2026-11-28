#!/usr/bin/env python3
"""Lossless offline migration from legacy cpa-helper (schema <= 202611180002)
to cpa-helper-next baseline schema (202611260001).

The source database is opened read-only and never modified.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sqlite3
import sys
import time
from pathlib import Path
from typing import Any

BASELINE_VERSION = 202611260001
SECRET_RE = re.compile(
    r"(?i)(bearer\s+)[^\s,;\"'<>]+|\bsk-[a-zA-Z0-9_-]+|((?:api[_-]?key|token|password|secret)\s*[=:]\s*)[^\s,;\"'<>]+|(://)[^/\s@]+@|\b[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}\b"
)


def extract_raw_metadata(raw_json: str, provider: str) -> tuple[str, str, str | None, str | None, str | None, int | None, str | None]:
    try:
        data = json.loads(raw_json)
    except Exception:
        return "", "", None, None, None, None, None
    if not isinstance(data, dict):
        return "", "", None, None, None, None, None

    def read_str(*keys: str) -> str | None:
        for k in keys:
            v = data.get(k)
            if isinstance(v, str):
                s = v.strip()
                if s:
                    return s
        return None

    def read_lower(*keys: str) -> str:
        s = read_str(*keys)
        return s.lower() if s else ""

    req_tier = read_lower("request_service_tier", "requestServiceTier")
    resp_tier = read_lower("response_service_tier", "responseServiceTier")
    svc_tier = read_lower("service_tier", "serviceTier")
    identity = " ".join(
        [
            (provider or "").lower(),
            read_lower("provider"),
            read_lower("executor_type", "executorType"),
            read_lower("auth_provider_snapshot", "authProviderSnapshot"),
            read_lower("auth_type", "authType"),
        ]
    )
    order = (req_tier, svc_tier, resp_tier) if "codex" in identity else (resp_tier, svc_tier, req_tier)
    effective_tier = next((t for t in order if t), "")

    auth_type = read_str("auth_type", "authType") or ""

    fail_code: int | None = None
    for k in ("fail_status_code", "failStatusCode"):
        v = data.get(k)
        if isinstance(v, (int, float)) and not isinstance(v, bool):
            iv = int(v)
            if 100 <= iv <= 599 and float(iv) == float(v):
                fail_code = iv
                break

    fail_summary = read_str("fail_summary", "failSummary")
    if (fail_code is None or fail_summary is None) and isinstance(data.get("fail"), dict):
        fail_obj = data["fail"]
        nested_code: int | None = None
        nv = fail_obj.get("status_code")
        if isinstance(nv, (int, float)) and not isinstance(nv, bool):
            iv = int(nv)
            if 100 <= iv <= 599 and float(iv) == float(nv):
                nested_code = iv
        nested_body = fail_obj.get("body").strip() if isinstance(fail_obj.get("body"), str) else ""
        nested_err_code = fail_obj.get("code").strip() if isinstance(fail_obj.get("code"), str) else ""
        is_failed = bool(data.get("failed"))
        if is_failed or nested_body or nested_err_code or (nested_code is not None and nested_code >= 400):
            if fail_code is None and nested_code is not None:
                fail_code = nested_code
            if fail_summary is None:
                fail_summary = nested_body or nested_err_code or None

    if fail_summary is not None:
        if len(fail_summary) > 2048:
            fail_summary = fail_summary[:2048]
        for sk in ("api_key", "apiKey", "authorization", "access_token", "refresh_token", "source", "source_account", "auth_index", "authIndex"):
            sv = data.get(sk)
            if isinstance(sv, str) and sv:
                fail_summary = fail_summary.replace(sv, "[redacted]")
        fail_summary = SECRET_RE.sub("[redacted]", fail_summary)
        if len(fail_summary) > 2048:
            fail_summary = fail_summary[:2048]

    requested_model = read_str("requested_model", "requestedModel")
    resolved_model = read_str("resolved_model", "resolvedModel", "analytics_model")
    response_model = read_str("response_model", "responseModel")
    return effective_tier, auth_type, requested_model, resolved_model, response_model, fail_code, fail_summary


def load_baseline_sql(schema_path: Path) -> str:
    content = schema_path.read_text(encoding="utf-8")
    up = content.split("-- +goose Down")[0]
    up = up.replace("-- +goose Up", "")
    return up.strip()


def table_columns(conn: sqlite3.Connection, table: str) -> list[str]:
    return [row[1] for row in conn.execute(f'PRAGMA table_info("{table}")')]


def copy_common_columns(src: sqlite3.Connection, dst: sqlite3.Connection, table: str, replace: bool = False) -> int:
    src_cols = table_columns(src, table)
    dst_cols = set(table_columns(dst, table))
    common = [c for c in src_cols if c in dst_cols]
    if not common:
        return 0
    col_list = ", ".join(f'"{c}"' for c in common)
    placeholders = ", ".join("?" for _ in common)
    verb = "INSERT OR REPLACE" if replace else "INSERT"
    rows = src.execute(f'SELECT {col_list} FROM "{table}"').fetchall()
    if rows:
        dst.executemany(f'{verb} INTO "{table}" ({col_list}) VALUES ({placeholders})', rows)
    return len(rows)


def compute_pending_quota_ids(src: sqlite3.Connection) -> set[int]:
    pending: set[int] = set()
    # Only uncovered (recent) user-quota records without a charge row should be marked unsettled;
    # historical snapshot_covered=1 rows from before quota billing was enabled must not be retroactively re-billed.
    query_user = """
        SELECT r.id
        FROM usage_records r
        JOIN users u ON u.username = r.usage_username
        LEFT JOIN user_quota_charges c ON c.usage_record_id = r.id
        WHERE r.snapshot_covered = 0
          AND (u.quota_lifetime_usd IS NOT NULL OR u.quota_monthly_usd IS NOT NULL)
          AND (u.quota_started_at IS NULL OR r.timestamp >= u.quota_started_at)
          AND c.usage_record_id IS NULL
    """
    for (rid,) in src.execute(query_user):
        pending.add(rid)

    query_key = """
        SELECT r.id
        FROM usage_records r
        JOIN api_key_quota_hashes h ON h.api_key_hash = r.api_key_hash
        JOIN api_key_quotas q ON q.id = h.quota_id
        LEFT JOIN api_key_quota_charges c ON c.dedupe_key = r.dedupe_key
        WHERE q.limit_usd IS NOT NULL
          AND (q.started_at IS NULL OR r.timestamp >= q.started_at)
          AND c.dedupe_key IS NULL
    """
    for (rid,) in src.execute(query_key):
        pending.add(rid)
    return pending


def merge_charges(dst_charges: dict[str, Any], src_charges: dict[str, Any]) -> None:
    for key, ch in src_charges.items():
        if not isinstance(ch, dict):
            continue
        cur = dst_charges.get(key)
        if cur is None:
            dst_charges[key] = dict(ch)
        else:
            cur["Records"] = int(cur.get("Records", 0)) + int(ch.get("Records", 0))
            cur["Unpriced"] = int(cur.get("Unpriced", 0)) + int(ch.get("Unpriced", 0))
            cur["Amount"] = round(float(cur.get("Amount", 0)) + float(ch.get("Amount", 0)), 8)
            cur["MonthlyDeducted"] = round(float(cur.get("MonthlyDeducted", 0)) + float(ch.get("MonthlyDeducted", 0)), 8)
            cur["LifetimeDeducted"] = round(float(cur.get("LifetimeDeducted", 0)) + float(ch.get("LifetimeDeducted", 0)), 8)


def migrate_usage_records(src: sqlite3.Connection, dst: sqlite3.Connection) -> int:
    pending_ids = compute_pending_quota_ids(src)
    select_sql = """
        SELECT id, created_at, timestamp, usage_username, api_key_description, provider, model,
               reasoning_effort, endpoint, source, source_account, request_id, auth, auth_index,
               latency_ms, ttft_ms, failed, input_tokens, output_tokens, cached_tokens,
               cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens,
               dedupe_key, api_key_hash, snapshot_covered, raw_json
        FROM usage_records
        ORDER BY id
    """
    insert_rec_sql = """
        INSERT INTO usage_records (
            id, created_at, timestamp, usage_username, api_key_description, provider, model,
            reasoning_effort, endpoint, source, source_account, request_id, auth, auth_index,
            latency_ms, ttft_ms, failed, input_tokens, output_tokens, cached_tokens,
            cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens,
            dedupe_key, api_key_hash, snapshot_covered, quota_settled,
            service_tier, auth_type, requested_model, resolved_model, response_model,
            fail_status_code, fail_summary
        ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
    """
    insert_payload_sql = "INSERT INTO usage_record_payloads (usage_record_id, raw_json) VALUES (?, ?)"

    cur = src.execute(select_sql)
    total = 0
    rec_batch: list[tuple[Any, ...]] = []
    payload_batch: list[tuple[Any, ...]] = []

    while True:
        rows = cur.fetchmany(5000)
        if not rows:
            break
        for row in rows:
            rid = row[0]
            provider = row[5] or ""
            raw_json = row[27] if row[27] is not None else "{}"
            tier, auth_type, req_m, res_m, resp_m, fail_code, fail_summary = extract_raw_metadata(raw_json, provider)
            settled = 0 if rid in pending_ids else 1
            rec_batch.append(
                (
                    *row[:27],
                    settled,
                    tier,
                    auth_type,
                    req_m,
                    res_m,
                    resp_m,
                    fail_code,
                    fail_summary,
                )
            )
            payload_batch.append((rid, raw_json))
        dst.executemany(insert_rec_sql, rec_batch)
        dst.executemany(insert_payload_sql, payload_batch)
        total += len(rec_batch)
        rec_batch.clear()
        payload_batch.clear()
    return total


def migrate_usage_snapshots(src: sqlite3.Connection, dst: sqlite3.Connection) -> int:
    rows = src.execute(
        "SELECT day, usage_username, api_key_hash, provider, model, endpoint, aggregates_json, CAST(updated_at AS TEXT) FROM usage_snapshots"
    ).fetchall()
    merged: dict[tuple[str, str, str, str, str, str, int, str], dict[str, Any]] = {}
    for day, user, key_hash, provider, model, endpoint, raw, updated_at in rows:
        try:
            buckets = json.loads(raw) if raw else []
        except Exception:
            buckets = []
        if not isinstance(buckets, list):
            continue
        for b in buckets:
            if not isinstance(b, dict):
                continue
            failed = 1 if b.get("Failed") else 0
            desc = str(b.get("Description") or "")
            pk = (day or "", user or "", key_hash or "", provider or "", model or "", endpoint or "", failed, desc)
            cur = merged.get(pk)
            first_at = str(b.get("First") or "")
            if first_at.startswith("0001-01-01"):
                first_at = ""
            last_at = str(b.get("Last") or "")
            if last_at.startswith("0001-01-01"):
                last_at = ""
            charges = b.get("Charges") if isinstance(b.get("Charges"), dict) else {}
            if cur is None:
                merged[pk] = {
                    "requests": int(b.get("Requests") or 0),
                    "input": int(b.get("Input") or 0),
                    "output": int(b.get("Output") or 0),
                    "cached": int(b.get("Cached") or 0),
                    "cache_read": int(b.get("CacheRead") or 0),
                    "cache_creation": int(b.get("CacheCreation") or 0),
                    "reasoning": int(b.get("Reasoning") or 0),
                    "total": int(b.get("Total") or 0),
                    "cost": float(b.get("Cost") or 0.0),
                    "unpriced": int(b.get("Unpriced") or 0),
                    "ttft_sum": float(b.get("TTFTSum") or 0.0),
                    "ttft_count": int(b.get("TTFTCount") or 0),
                    "first_at": first_at,
                    "last_at": last_at,
                    "charges": dict(charges),
                    "updated_at": updated_at,
                }
            else:
                cur["requests"] += int(b.get("Requests") or 0)
                cur["input"] += int(b.get("Input") or 0)
                cur["output"] += int(b.get("Output") or 0)
                cur["cached"] += int(b.get("Cached") or 0)
                cur["cache_read"] += int(b.get("CacheRead") or 0)
                cur["cache_creation"] += int(b.get("CacheCreation") or 0)
                cur["reasoning"] += int(b.get("Reasoning") or 0)
                cur["total"] += int(b.get("Total") or 0)
                cur["cost"] = round(cur["cost"] + float(b.get("Cost") or 0.0), 8)
                cur["unpriced"] += int(b.get("Unpriced") or 0)
                cur["ttft_sum"] += float(b.get("TTFTSum") or 0.0)
                cur["ttft_count"] += int(b.get("TTFTCount") or 0)
                if first_at and (not cur["first_at"] or first_at < cur["first_at"]):
                    cur["first_at"] = first_at
                if last_at and (not cur["last_at"] or last_at > cur["last_at"]):
                    cur["last_at"] = last_at
                if charges:
                    merge_charges(cur["charges"], charges)
                if updated_at > cur["updated_at"]:
                    cur["updated_at"] = updated_at

    insert_sql = """
        INSERT INTO usage_snapshots (
            day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description,
            requests, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
            reasoning_tokens, total_tokens, cost_usd, unpriced_count, ttft_sum, ttft_count,
            first_at, last_at, charges_json, updated_at
        ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
    """
    payload = [
        (
            *pk,
            v["requests"],
            v["input"],
            v["output"],
            v["cached"],
            v["cache_read"],
            v["cache_creation"],
            v["reasoning"],
            v["total"],
            v["cost"],
            v["unpriced"],
            v["ttft_sum"],
            v["ttft_count"],
            v["first_at"],
            v["last_at"],
            json.dumps(v["charges"], separators=(",", ":")) if v["charges"] else "",
            v["updated_at"],
        )
        for pk, v in merged.items()
    ]
    if payload:
        dst.executemany(insert_sql, payload)
    return len(payload)


def verify_parity(src: sqlite3.Connection, dst: sqlite3.Connection) -> dict[str, Any]:
    report: dict[str, Any] = {}

    src_u = src.execute(
        "SELECT COUNT(*), COALESCE(SUM(failed),0), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(cached_tokens),0), COALESCE(SUM(total_tokens),0) FROM usage_records"
    ).fetchone()
    dst_u = dst.execute(
        "SELECT COUNT(*), COALESCE(SUM(failed),0), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(cached_tokens),0), COALESCE(SUM(total_tokens),0) FROM usage_records"
    ).fetchone()
    if src_u != dst_u:
        raise RuntimeError(f"usage_records mismatch: src={src_u} dst={dst_u}")

    dst_payloads = dst.execute("SELECT COUNT(*) FROM usage_record_payloads").fetchone()[0]
    if dst_payloads != dst_u[0]:
        raise RuntimeError(f"usage_record_payloads count {dst_payloads} != usage_records {dst_u[0]}")

    src_snap_reqs, src_snap_tokens, src_snap_cost = 0, 0, 0.0
    for (raw,) in src.execute("SELECT aggregates_json FROM usage_snapshots"):
        for b in json.loads(raw):
            src_snap_reqs += int(b.get("Requests") or 0)
            src_snap_tokens += int(b.get("Total") or 0)
            src_snap_cost += float(b.get("Cost") or 0.0)
    dst_snap_reqs, dst_snap_tokens, dst_snap_cost = dst.execute(
        "SELECT COALESCE(SUM(requests),0), COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost_usd),0) FROM usage_snapshots"
    ).fetchone()
    if src_snap_reqs != dst_snap_reqs or src_snap_tokens != dst_snap_tokens or abs(src_snap_cost - dst_snap_cost) > 1e-5:
        raise RuntimeError(
            f"usage_snapshots mismatch: src=({src_snap_reqs},{src_snap_tokens},{src_snap_cost:.8f}) "
            f"dst=({dst_snap_reqs},{dst_snap_tokens},{dst_snap_cost:.8f})"
        )

    for tbl in (
        "app_settings",
        "users",
        "user_api_keys",
        "model_prices",
        "api_key_quotas",
        "api_key_quota_hashes",
        "api_key_quota_charges",
        "user_quota_charges",
        "usage_archive_dedup",
        "usage_snapshot_days",
        "credential_usage_totals",
    ):
        sc = src.execute(f'SELECT COUNT(*) FROM "{tbl}"').fetchone()[0]
        dc = dst.execute(f'SELECT COUNT(*) FROM "{tbl}"').fetchone()[0]
        if sc != dc:
            raise RuntimeError(f"table {tbl} count mismatch: src={sc} dst={dc}")

    fk_errors = dst.execute("PRAGMA foreign_key_check").fetchall()
    if fk_errors:
        raise RuntimeError(f"foreign_key_check failed: {fk_errors[:5]}")
    integrity = dst.execute("PRAGMA integrity_check").fetchall()
    if integrity != [("ok",)]:
        raise RuntimeError(f"integrity_check failed: {integrity}")

    report["usage_records"] = {"count": dst_u[0], "failed": dst_u[1], "total_tokens": dst_u[5], "payloads": dst_payloads}
    report["usage_snapshots"] = {"requests": dst_snap_reqs, "total_tokens": dst_snap_tokens, "cost_usd": round(dst_snap_cost, 6)}
    return report


def migrate(source: Path, target: Path, schema_path: Path) -> None:
    t0 = time.monotonic()
    if target.exists():
        raise FileExistsError(f"target already exists: {target} (remove or choose a new path)")
    target.parent.mkdir(parents=True, exist_ok=True)

    src = sqlite3.connect(f"file:{source.resolve()}?mode=ro", uri=True)
    dst = sqlite3.connect(str(target))
    try:
        dst.execute("PRAGMA journal_mode=WAL")
        dst.execute("PRAGMA synchronous=OFF")
        dst.execute("PRAGMA temp_store=MEMORY")
        dst.execute("PRAGMA foreign_keys=OFF")

        # 1. Create baseline schema & goose version table.
        baseline_sql = load_baseline_sql(schema_path)
        dst.executescript(baseline_sql)
        dst.executescript(
            f"""
            CREATE TABLE IF NOT EXISTS goose_db_version (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                version_id INTEGER NOT NULL,
                is_applied INTEGER NOT NULL,
                tstamp TIMESTAMP DEFAULT (datetime('now'))
            );
            INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1);
            INSERT INTO goose_db_version (version_id, is_applied) VALUES ({BASELINE_VERSION}, 1);
            """
        )

        # 2. Copy all tables in a single transaction.
        dst.execute("BEGIN")
        for tbl in (
            "app_settings",
            "users",
            "user_api_keys",
            "collector_state",
            "model_prices",
            "api_key_quotas",
            "api_key_quota_hashes",
            "api_key_quota_charges",
            "credential_usage_totals",
            "credential_usage_coverage",
            "usage_snapshot_state",
            "usage_snapshot_days",
            "usage_archive_dedup",
            "user_card_shop_favorites",
            "user_card_shop_tags",
        ):
            copy_common_columns(src, dst, tbl, replace=True)

        rec_count = migrate_usage_records(src, dst)
        copy_common_columns(src, dst, "user_quota_charges", replace=True)
        snap_count = migrate_usage_snapshots(src, dst)

        # Sync sqlite_sequence so AUTOINCREMENT continues cleanly after migrated max IDs.
        for tbl in ("users", "model_prices", "usage_records", "user_quota_charges", "user_card_shop_favorites", "user_card_shop_tags"):
            max_id = dst.execute(f'SELECT COALESCE(MAX(id), 0) FROM "{tbl}"').fetchone()[0]
            if max_id > 0:
                dst.execute("DELETE FROM sqlite_sequence WHERE name = ?", (tbl,))
                dst.execute("INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)", (tbl, max_id))

        dst.commit()

        # 3. Verify FKs, integrity, parity, and analyze.
        dst.execute("PRAGMA foreign_keys=ON")
        dst.execute("PRAGMA synchronous=NORMAL")
        dst.execute("ANALYZE")
        dst.execute("PRAGMA wal_checkpoint(TRUNCATE)")
        report = verify_parity(src, dst)

        elapsed = time.monotonic() - t0
        src_mb = source.stat().st_size / (1024 * 1024)
        dst_mb = target.stat().st_size / (1024 * 1024)
        print(f"Migration completed in {elapsed:.2f}s")
        print(f"Source DB: {src_mb:.2f} MB -> Target DB: {dst_mb:.2f} MB (saved {src_mb - dst_mb:.2f} MB / {(1 - dst_mb / src_mb) * 100:.1f}%)")
        print(f"Migrated usage_records={rec_count}, usage_snapshots_rows={snap_count}")
        print("Parity check PASSED:", json.dumps(report))
    finally:
        src.close()
        dst.close()


def main() -> int:
    parser = argparse.ArgumentParser(description="Migrate legacy cpa-helper SQLite DB to cpa-helper-next baseline schema.")
    parser.add_argument("--source", required=True, type=Path, help="Path to legacy cpa_helper.sqlite3")
    parser.add_argument("--target", required=True, type=Path, help="Path to output cpa_helper_next.sqlite3")
    parser.add_argument(
        "--schema",
        type=Path,
        default=Path(__file__).resolve().parent.parent / "backend" / "migrations" / "202611260001_initial_schema.sql",
        help="Path to baseline schema SQL",
    )
    args = parser.parse_args()
    migrate(args.source, args.target, args.schema)
    return 0


if __name__ == "__main__":
    sys.exit(main())
