import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.errors import StateError
from vacancy_digest.links import DEFAULT_CHAT_ID
from vacancy_digest.pipeline import DATE_FLOOR_SKEW, atomic_write, run_cycle
from vacancy_digest.state import StateStore
from support import NOW, ack, cycle, default_filters, message


DOCKER = "#вакансия\nDocker, Kubernetes, Ansible, Terraform, Prometheus."


class CheckpointTests(unittest.TestCase):
    def setUp(self):
        self.tmp = __import__("tempfile").TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)
        self.db = self.dir / "state.sqlite"
        self.output = self.dir / "digest.json"

    def test_replay_keeps_the_same_digest_until_ack(self):
        first = message(11, "#вакансия DevOps инженер")
        later = message(12, "#вакансия SRE", hours_ago=0.2)
        prepared = cycle(self.db, [first], output=self.output)
        self.assertEqual(prepared.mode, "new")
        self.assertEqual(prepared.payload["status"], "pending")
        self.assertTrue(prepared.payload["delivery"]["requires_ack"])
        self.assertEqual(prepared.payload["items"][0]["link"], "https://t.me/c/2941121338/11")
        self.assertIn("вакансия", self.output.read_text(encoding="utf-8"))
        self.assertNotIn("\\u0432", self.output.read_text(encoding="utf-8"))

        replayed = cycle(self.db, [first, later], output=self.output)
        self.assertEqual(replayed.mode, "replay")
        self.assertEqual(replayed.raw, prepared.raw)
        self.assertEqual(self.output.read_bytes(), prepared.raw)
        self.assertEqual([item["message_id"] for item in replayed.payload["items"]], [11])
        with StateStore(self.db) as state:
            pending = state.get_pending()
            self.assertIsNotNone(pending)
            self.assertEqual(pending[1], prepared.raw)
            self.assertEqual(state.last_prepared_message_id, 11)

        acked = ack(self.db)
        self.assertTrue(acked["acked"])
        self.assertEqual(acked["digest_id"], prepared.payload["digest_id"])
        again = ack(self.db)
        self.assertFalse(again["acked"])
        self.assertEqual(again["reason"], "no_pending")

        caught_up = cycle(self.db, [first, later], output=self.output)
        self.assertEqual(caught_up.mode, "new")
        self.assertNotEqual(caught_up.payload["digest_id"], prepared.payload["digest_id"])
        self.assertEqual([item["message_id"] for item in caught_up.payload["items"]], [12])

    def test_ack_of_another_id_does_not_release_the_pending_digest(self):
        prepared = cycle(self.db, [message(4)], output=self.output)
        rejected = ack(self.db, digest_id="someone-else")
        self.assertEqual(rejected["reason"], "digest_id_mismatch")
        self.assertEqual(rejected["digest_id"], prepared.payload["digest_id"])
        replayed = cycle(self.db, [message(4), message(5)], output=self.output)
        self.assertEqual(replayed.mode, "replay")

    def test_items_are_chronological_and_cursor_is_the_highest_id(self):
        newer = message(2, "#вакансия DevOps", hours_ago=0)
        older = message(3, "#вакансия SRE", hours_ago=2)
        result = cycle(self.db, [newer, older], output=self.output)
        self.assertEqual([item["message_id"] for item in result.payload["items"]], [3, 2])
        self.assertEqual(result.payload["through_message_id"], 3)

    def test_catch_up_after_downtime_does_not_skip_ids(self):
        posts = [message(i, hours_ago=5 - i * 0.1) for i in range(1, 6)]
        first = cycle(self.db, posts, output=self.output, max_messages=2)
        self.assertEqual([item["message_id"] for item in first.payload["items"]], [1, 2])
        self.assertEqual(first.payload["through_message_id"], 2)
        held = cycle(self.db, posts, output=self.output, max_messages=2)
        self.assertEqual(held.mode, "replay")
        self.assertEqual([item["message_id"] for item in held.payload["items"]], [1, 2])

        ack(self.db)
        second = cycle(self.db, posts, output=self.output, max_messages=2)
        self.assertEqual([item["message_id"] for item in second.payload["items"]], [3, 4])
        ack(self.db)
        third = cycle(self.db, posts, output=self.output, max_messages=2)
        self.assertEqual([item["message_id"] for item in third.payload["items"]], [5])
        self.assertEqual(third.payload["through_message_id"], 5)

    def test_non_matching_messages_advance_the_cursor(self):
        posts = [
            message(1, "#вакансия DevOps"),
            message(2, DOCKER),
            message(3, "#вакансия системный администратор"),
        ]
        result = cycle(self.db, posts, output=self.output)
        self.assertEqual([item["message_id"] for item in result.payload["items"]], [1, 3])
        self.assertEqual(result.payload["through_message_id"], 3)
        with StateStore(self.db) as state:
            self.assertEqual(state.list_processed(), [(1, 1), (2, 0), (3, 1)])
        ack(self.db)
        nxt = message(4, "#вакансия SRE")
        caught_up = cycle(self.db, posts + [nxt], output=self.output)
        self.assertEqual([item["message_id"] for item in caught_up.payload["items"]], [4])

    def test_quiet_page_does_not_block_the_next_match(self):
        quiet = cycle(
            self.db,
            [message(1, DOCKER), message(2, DOCKER)],
            output=self.output,
            max_messages=2,
        )
        self.assertEqual(quiet.mode, "empty")
        self.assertFalse(quiet.payload["delivery"]["requires_ack"])
        with StateStore(self.db) as state:
            self.assertIsNone(state.get_pending())
            self.assertEqual(state.last_prepared_message_id, 2)
        nxt = cycle(
            self.db,
            [message(1, DOCKER), message(2, DOCKER), message(3, "#вакансия DevOps")],
            output=self.output,
            max_messages=2,
        )
        self.assertEqual(nxt.mode, "new")
        self.assertEqual([item["message_id"] for item in nxt.payload["items"]], [3])

    def test_failed_write_does_not_move_the_cursor(self):
        def boom(path, data):
            raise OSError(28, "No space left on device")

        with self.assertRaises(OSError):
            cycle(self.db, [message(8)], output=self.output, writer=boom)
        self.assertFalse(self.output.exists())
        with StateStore(self.db) as state:
            self.assertFalse(state.bootstrapped)
            self.assertIsNone(state.get_pending())
            self.assertEqual(state.last_prepared_message_id, 0)

    def test_failed_commit_after_write_does_not_move_the_cursor(self):
        with StateStore(self.db) as state:
            def fail(prepared, *, chat_id):
                raise StateError("simulated")

            state.commit_prepared = fail  # type: ignore[method-assign]
            with self.assertRaises(StateError):
                run_cycle(
                    state,
                    [message(8)],
                    now=NOW,
                    lookback_hours=24,
                    chat_id=DEFAULT_CHAT_ID,
                    output_path=self.output,
                    filters=default_filters(),
                )
        self.assertTrue(self.output.exists())
        with StateStore(self.db) as state:
            self.assertFalse(state.bootstrapped)
            self.assertIsNone(state.get_pending())
            self.assertEqual(state.last_prepared_message_id, 0)

    def test_atomic_write_replaces_destination(self):
        self.output.write_bytes(b"old")
        atomic_write(self.output, "новое\n".encode("utf-8"))
        self.assertEqual(self.output.read_text(encoding="utf-8"), "новое\n")
        self.assertEqual(list(self.dir.glob(".digest-*")), [])

    def test_state_is_bound_to_one_chat(self):
        prepared = cycle(self.db, [message(6)], output=self.output)
        raw = self.output.read_bytes()
        with self.assertRaises(StateError):
            cycle(self.db, [message(7)], output=self.output, chat_id=-1001234567890)
        self.assertEqual(self.output.read_bytes(), raw)
        with StateStore(self.db) as state:
            self.assertEqual(state.chat_id, DEFAULT_CHAT_ID)
            self.assertEqual(state.get_pending()[0], prepared.payload["digest_id"])

    def test_empty_follow_up_keeps_the_date_floor(self):
        cycle(self.db, [message(15)], output=self.output)
        ack(self.db)
        with StateStore(self.db) as state:
            floor = state.not_before_raw
        cycle(self.db, [], output=self.output, history_exhausted=True)
        with StateStore(self.db) as state:
            self.assertEqual(state.not_before_raw, floor)
            self.assertEqual(state.last_prepared_message_id, 15)
        self.assertGreater(DATE_FLOOR_SKEW.total_seconds(), 0)


if __name__ == "__main__":
    unittest.main()
