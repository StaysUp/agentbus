import unittest

import agenttest


class CacheDecisionTest(unittest.TestCase):
    def test_wal_must_be_a_word(self):
        for reply, expected in (
            ("SQLite on one machine avoids another firewall rule.", False),
            ("SQLite on one machine with WAL.", True),
            ("SQLite (wal) needs no extra server.", True),
            ("SQLite with PRAGMA journal_mode=WAL on one machine.", True),
            ("SQLite with WAL.", False),
            ("WAL on one machine.", False),
            (None, False),
        ):
            with self.subTest(reply=reply):
                result = agenttest.check(None, 3, None, None, reply, {})
                self.assertEqual(result["done"], expected)
