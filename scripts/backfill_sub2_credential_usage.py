#!/usr/bin/env python3
"""Recover credential totals from verified sub2api migration JSONL exports.

Dry run by default. This never changes request snapshots, balances or key limits.
Use the exports from the original migration, and explicitly identify the source
account and its operator-confirmed credential email. Run after Helper migrations.
"""
import argparse
import datetime as dt
import decimal
import json
import sqlite3
from pathlib import Path

TZ = dt.timezone(dt.timedelta(hours=8))


def timestamp(value):
    stamp = dt.datetime.fromisoformat(str(value).replace('Z', '+00:00'))
    if stamp.tzinfo is None:
        raise ValueError('Source timestamp has no timezone')
    return stamp.astimezone(TZ).isoformat(timespec='microseconds')


def source_records(paths):
    seen = {}
    for path in paths:
        with Path(path).open() as stream:
            for line in stream:
                row = json.loads(line)
                source_id = row.get('id')
                if isinstance(source_id, bool) or not isinstance(source_id, int) or source_id <= 0:
                    raise ValueError('Invalid source usage identity')
                values = [row.get(key) for key in ('account', 'provider', 'timestamp', 'input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_creation_tokens', 'actual_cost')]
                if source_id in seen:
                    if seen[source_id] != values:
                        raise ValueError('Conflicting duplicate source usage identity')
                    continue
                seen[source_id] = values
                yield row


def backfill(connection, sources, source_account, credential_account, apply=False):
    if '@' not in credential_account or not credential_account.strip() or not source_account.strip():
        raise ValueError('Explicit source account and credential email are required')
    columns = {row[1] for row in connection.execute('PRAGMA table_info(usage_archive_dedup)')}
    migrated = {'credential_accounted', 'credential_legacy'} <= columns
    if apply and not migrated:
        raise ValueError('Run the new cpa-helper-next migrate command before applying this backfill')
    # Readers get one consistent snapshot; writers claim and accumulate atomically.
    connection.execute('BEGIN IMMEDIATE' if apply else 'BEGIN')
    try:
        if migrated:
            archived = {row[0]: (bool(row[1]), bool(row[2])) for row in connection.execute('SELECT dedupe_key,credential_accounted,credential_legacy FROM usage_archive_dedup')}
        else:
            archived = {row[0]: (False, True) for row in connection.execute('SELECT dedupe_key FROM usage_archive_dedup')}
        metrics = {'archived_matches': 0, 'already_accounted': 0, 'unmatched_account': 0, 'requests_to_add': 0, 'tokens_to_add': 0}
        amount = decimal.Decimal(0)
        groups = {}
        for row in source_records(sources):
            key = 'sub2api:usage:' + str(row['id'])
            flags = archived.get(key)
            # A source export may overlap live details. Only exact archived
            # tombstones are eligible; live records must never be counted twice.
            if flags is None or not flags[1]:
                continue
            metrics['archived_matches'] += 1
            if flags[0]:
                metrics['already_accounted'] += 1
                continue
            if row['account'] != source_account:
                metrics['unmatched_account'] += 1
                continue
            if row['provider'] != 'openai':
                raise ValueError('Unexpected source provider; do not guess credential attribution')
            tokens = [row[name] for name in ('input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_creation_tokens')]
            if any(isinstance(value, bool) or not isinstance(value, int) or value < 0 for value in tokens):
                raise ValueError('Invalid source token counters')
            cost = decimal.Decimal(str(row['actual_cost']))
            if not cost.is_finite() or cost < 0:
                raise ValueError('Invalid source frozen cost')
            stamp = timestamp(row['timestamp'])
            input_count = tokens[0] + tokens[2] + tokens[3]
            total_count = input_count + tokens[1]
            if apply:
                claimed = connection.execute('UPDATE usage_archive_dedup SET credential_accounted=1 WHERE dedupe_key=? AND credential_accounted=0 AND credential_legacy=1', (key,)).rowcount
                if claimed != 1:
                    raise ValueError('Archived record changed during backfill')
            metrics['requests_to_add'] += 1
            metrics['tokens_to_add'] += total_count
            amount += cost
            identity = ('openai', '', source_account, source_account, credential_account)
            group = groups.setdefault(identity, [0, 0, 0, 0, 0, decimal.Decimal(0), stamp, stamp])
            group[0] += 1
            group[1] += input_count
            group[2] += tokens[1]
            group[3] += tokens[2]
            group[4] += total_count
            group[5] += cost
            group[6] = min(group[6], stamp)
            group[7] = max(group[7], stamp)
        if apply:
            for identity, values in groups.items():
                requests, input_count, output, cached, total, cost, first, last = values
                connection.execute('''INSERT INTO credential_usage_totals
                    (provider,auth_index,source_account,auth_label,source,requests,failed,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd,unpriced,first_at,last_at)
                    VALUES(?,?,?,?,?,?,0,?,?,?,?,?,0,?,?)
                    ON CONFLICT(provider,auth_index,source_account,auth_label,source) DO UPDATE SET
                    requests=requests+excluded.requests,input_tokens=input_tokens+excluded.input_tokens,
                    output_tokens=output_tokens+excluded.output_tokens,cached_tokens=cached_tokens+excluded.cached_tokens,
                    total_tokens=total_tokens+excluded.total_tokens,cost_usd=ROUND(cost_usd+excluded.cost_usd,8),
                    first_at=MIN(first_at,excluded.first_at),last_at=MAX(last_at,excluded.last_at)''',
                    identity + (requests, input_count, output, cached, total, float(cost), first, last))
            connection.commit()
        else:
            connection.rollback()
        metrics['frozen_cost_to_add'] = str(amount)
        metrics['applied'] = apply
        metrics['schema_ready'] = migrated
        return metrics
    except BaseException:
        connection.rollback()
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--db', required=True)
    parser.add_argument('--source', action='append', required=True, help='Original immutable migration JSONL; may repeat/overlap')
    parser.add_argument('--source-account', required=True, help='Exact account name in the original sub2api export')
    parser.add_argument('--credential-account', required=True, help='Operator-confirmed credential email, never inferred from provider')
    parser.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    path = Path(args.db).resolve().as_uri()
    connection = sqlite3.connect(path + ('?mode=rw' if args.apply else '?mode=ro'), uri=True, timeout=60, isolation_level=None)
    try:
        print(json.dumps(backfill(connection, args.source, args.source_account, args.credential_account, args.apply), ensure_ascii=False))
    finally:
        connection.close()


if __name__ == '__main__':
    main()
