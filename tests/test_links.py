import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.links import (
    DEFAULT_CHAT_ID,
    DEFAULT_SOURCE_LINK,
    EXAMPLE_MESSAGE_ID,
    message_link,
    normalize_chat_id,
    parse_private_link,
)
from vacancy_digest.models import topic_id_from_reply


class LinkTests(unittest.TestCase):
    def test_example_link_roundtrip(self):
        chat_id, message_id = parse_private_link(DEFAULT_SOURCE_LINK)
        self.assertEqual(chat_id, -1002941121338)
        self.assertEqual(chat_id, DEFAULT_CHAT_ID)
        self.assertEqual(message_id, 513068)
        self.assertEqual(message_id, EXAMPLE_MESSAGE_ID)
        self.assertEqual(message_link(chat_id, message_id), "https://t.me/c/2941121338/513068")

    def test_positive_internal_id_is_normalized(self):
        self.assertEqual(normalize_chat_id(2941121338), -1002941121338)

    def test_http_link_parses(self):
        chat_id, message_id = parse_private_link("http://t.me/c/2941121338/513068")
        self.assertEqual((chat_id, message_id), (-1002941121338, 513068))

    def test_public_link_is_rejected(self):
        with self.assertRaises(ValueError):
            parse_private_link("https://t.me/somechannel/1")

    def test_basic_group_has_no_private_link(self):
        with self.assertRaises(ValueError):
            message_link(-12345, 1)

    def test_normal_reply_is_not_a_topic(self):
        reply = type("Reply", (), {"forum_topic": False, "reply_to_top_id": None, "reply_to_msg_id": 4})()
        self.assertIsNone(topic_id_from_reply(reply))

    def test_forum_topic_id_is_exposed_for_later_inspection(self):
        reply = type(
            "Reply",
            (),
            {"forum_topic": True, "reply_to_top_id": 9, "reply_to_msg_id": 4},
        )()
        self.assertEqual(topic_id_from_reply(reply), 9)


if __name__ == "__main__":
    unittest.main()
