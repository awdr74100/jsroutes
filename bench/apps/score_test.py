"""Tests of score.py's matching: python3 -I bench/apps/score_test.py"""

import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import score  # noqa: E402


class Partial(unittest.TestCase):
    doc = score.Document(
        [
            ("GET", "/api/v1/items/{id}/events"),
            ("GET", "/api/users/me"),
            ("POST", "/api/users/{id}/avatar"),
            ("GET", "/status"),
            ("GET", "/api/health"),
            ("GET", "/aa/bb/cc/dd/ee/ff"),
        ]
    )

    def test_rest_behind_a_base_of_literal_segments(self):
        self.assertEqual(self.doc.partial("/users/me", "/api"), {"/api/users/me"})
        self.assertEqual(self.doc.partial("/v1/items/{x}/events", ""), {"/api/v1/items/{x}/events"})
        self.assertEqual(self.doc.partial("/users/{x}/avatar", ""), {"/api/users/{x}/avatar"})

    def test_a_literal_never_lands_on_a_placeholder(self):
        # a base free to choose would let any word fill {id}
        self.assertEqual(self.doc.partial("/zzz/events", "/api"), set())
        self.assertEqual(self.doc.partial("/qzjunk/avatar", ""), set())
        self.assertEqual(self.doc.partial("/users/123/avatar", ""), set())

    def test_a_placeholder_only_on_a_placeholder(self):
        self.assertEqual(self.doc.partial("/users/{x}", "/api"), set())

    def test_one_segment_only_behind_no_base_or_the_prefix(self):
        self.assertEqual(self.doc.partial("/status", "/api"), {"/status"})
        self.assertEqual(self.doc.partial("/health", "/api"), {"/api/health"})
        self.assertEqual(self.doc.partial("/me", "/api"), set())
        self.assertEqual(self.doc.partial("/health", ""), set())

    def test_a_base_of_at_most_three_segments(self):
        self.assertEqual(self.doc.partial("/{x}/events", ""), {"/api/v1/items/{x}/events"})
        self.assertEqual(self.doc.partial("/dd/ee/ff", ""), {"/aa/bb/cc/dd/ee/ff"})
        self.assertEqual(self.doc.partial("/ee/ff", ""), set())  # behind four


if __name__ == "__main__":
    unittest.main()
