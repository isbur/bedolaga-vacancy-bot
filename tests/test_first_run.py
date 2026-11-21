import sys
import unittest
from datetime import timedelta
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.links import EXAMPLE_MESSAGE_ID
from vacancy_digest.pipeline import DATE_FLOOR_SKEW
from vacancy_digest.state import StateStore
from support import NOW, ack, cycle, message


class FirstRunTests(unittest.TestCase):
    def setUp(self):
        self.tmp = __import__("tempfile").TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)
        self.db = self.dir / "state.sqlite"
        self.output = self.dir / "digest.json"

    def test_lookback_excludes_older_posts(self):
        old = message(1, hours_ago=48)
        recent = message(2, hours_ago=1)
        result = cycle(self.db, [old, recent], output=self.output, lookback_hours=24)
        self.assertTrue(result.payload["first_run"])
        self.assertEqual([item["message_id"] for item in result.payload["items"]], [2])
        self.assertEqual(result.payload["through_message_id"], 2)
        window = NOW - timedelta(hours=24)
        self.assertEqual(result.payload["window_not_before"], window.isoformat())
        again = cycle(self.db, [old, recent], output=self.output, lookback_hours=24)
        self.assertEqual(again.mode, "replay")

    def test_example_message_id_is_not_a_starting_offset(self):
        # 513068 is higher than this in-window post. Using it as min_id would drop the post.
        result = cycle(self.db, [message(100, hours_ago=2)], output=self.output)
        self.assertEqual(result.payload["items"][0]["message_id"], 100)
        self.assertEqual(result.payload["example_message_id"], EXAMPLE_MESSAGE_ID)
        self.assertTrue(result.payload["example_message_is_not_offset"])
        self.assertIsNone(result.payload["topic_filter"])
        self.assertNotEqual(result.payload["through_message_id"], EXAMPLE_MESSAGE_ID)
        self.assertEqual(result.payload["telegram_writes"], False)

    def test_topic_id_is_kept_and_not_used_as_a_filter(self):
        result = cycle(self.db, [message(4, topic_id=77)], output=self.output)
        self.assertEqual(result.payload["items"][0]["topic_id"], 77)
        self.assertIsNone(result.payload["topic_filter"])

    def test_empty_first_scan_moves_the_floor_only_slightly(self):
        result = cycle(self.db, [], output=self.output, history_exhausted=True)
        self.assertEqual(result.mode, "empty")
        self.assertEqual(result.payload["item_count"], 0)
        self.assertFalse(result.payload["delivery"]["requires_ack"])
        with StateStore(self.db) as state:
            self.assertTrue(state.bootstrapped)
            self.assertEqual(state.last_prepared_message_id, 0)
            self.assertEqual(state.not_before_raw, (NOW - DATE_FLOOR_SKEW).isoformat())

        too_old = message(5, "#вакансия DevOps", minutes_ago=3)
        missed = cycle(self.db, [too_old], output=self.output)
        self.assertEqual(missed.payload["items"], [])

        fresh = message(6, "#вакансия SRE", minutes_ago=0.5)
        caught = cycle(self.db, [fresh], output=self.output)
        self.assertEqual([item["message_id"] for item in caught.payload["items"]], [6])

    def test_larger_lookback_after_bootstrap_does_not_resurrect_old_posts(self):
        cycle(self.db, [message(10, hours_ago=1)], output=self.output, lookback_hours=24)
        ack(self.db)
        old = message(11, hours_ago=30)
        recent = message(12, hours_ago=0.5)
        result = cycle(
            self.db,
            [old, recent],
            output=self.output,
            lookback_hours=1000,
        )
        self.assertFalse(result.payload["first_run"])
        self.assertEqual([item["message_id"] for item in result.payload["items"]], [12])

    def test_dates_are_timezone_aware(self):
        result = cycle(self.db, [message(3, hours_ago=1)], output=self.output, timezone_name="Europe/Moscow")
        self.assertTrue(result.payload["created_at"].endswith("+03:00"))
        self.assertIn("T15:00:00", result.payload["created_at"])
        self.assertTrue(result.payload["items"][0]["date"].endswith("+03:00"))


if __name__ == "__main__":
    unittest.main()
