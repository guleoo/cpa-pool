import json
import sqlite3
import tempfile
import unittest
from pathlib import Path
from backfill_sub2_credential_usage import backfill


class CredentialBackfillTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.db = sqlite3.connect(':memory:', isolation_level=None)
        self.addCleanup(self.db.close)
        self.db.execute('CREATE TABLE usage_archive_dedup(dedupe_key TEXT PRIMARY KEY,credential_accounted INTEGER DEFAULT 0,credential_legacy INTEGER DEFAULT 1)')
        migration = Path(__file__).resolve().parents[1] / 'backend/migrations/202611180001_credential_usage_totals.sql'
        schema = migration.read_text().split('ALTER TABLE usage_archive_dedup')[0]
        self.db.executescript(schema)
        self.db.execute("INSERT INTO usage_archive_dedup(dedupe_key) VALUES('sub2api:usage:1')")
        self.source = Path(self.temp.name) / 'source.jsonl'
        self.row = dict(id=1,account='cpa',provider='openai',timestamp='2026-10-26T12:00:00+08:00',input_tokens=10,output_tokens=2,cache_read_tokens=5,cache_creation_tokens=3,actual_cost='0.12345678')
        self.write([self.row, {**self.row, 'id': 2}])

    def write(self, rows):
        self.source.write_text(''.join(json.dumps(row) + '\n' for row in rows))

    def run_backfill(self, apply=False):
        return backfill(self.db, [self.source, self.source], 'cpa', 'account@example.com', apply)

    def test_dry_run_then_overlapping_replay_is_idempotent(self):
        report = self.run_backfill()
        self.assertEqual(report['requests_to_add'], 1)
        self.assertEqual(self.db.execute('SELECT count(*) FROM credential_usage_totals').fetchone()[0], 0)
        self.assertEqual(self.run_backfill(True)['requests_to_add'], 1)
        actual = self.db.execute('SELECT requests,input_tokens,output_tokens,cached_tokens,total_tokens,cost_usd FROM credential_usage_totals').fetchone()
        self.assertEqual(actual[:5], (1, 18, 2, 5, 20))
        self.assertAlmostEqual(actual[5], .12345678)
        self.assertEqual(self.run_backfill(True)['requests_to_add'], 0)
        self.assertEqual(self.db.execute('SELECT requests FROM credential_usage_totals').fetchone()[0], 1)

    def test_conflict_rolls_back_claim_and_amount(self):
        self.write([self.row, {**self.row, 'actual_cost': '999'}])
        with self.assertRaisesRegex(ValueError, 'Conflicting'):
            self.run_backfill(True)
        self.assertEqual(self.db.execute('SELECT credential_accounted FROM usage_archive_dedup').fetchone()[0], 0)
        self.assertEqual(self.db.execute('SELECT count(*) FROM credential_usage_totals').fetchone()[0], 0)

    def test_unknown_account_is_not_distributed(self):
        self.write([{**self.row, 'account': 'other'}])
        report = self.run_backfill(True)
        self.assertEqual(report['unmatched_account'], 1)
        self.assertEqual(report['requests_to_add'], 0)
        self.assertEqual(self.db.execute('SELECT credential_accounted FROM usage_archive_dedup').fetchone()[0], 0)


if __name__ == '__main__':
    unittest.main()
