import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import argparse
import asyncio
import io
import json
import os
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from types import SimpleNamespace
from unittest.mock import patch

from vacancy_digest.cli import main
from vacancy_digest.config import load_api_credentials, load_config_file, resolve_settings
from vacancy_digest.errors import ChatNotFound, ConfigError, FloodWaitExceeded
from vacancy_digest.filters import compile_filters, match_text
from vacancy_digest.links import DEFAULT_CHAT_ID, EXAMPLE_MESSAGE_ID
from vacancy_digest.pipeline import history_request_kwargs
from vacancy_digest.telegram_io import fetch_messages, resolve_chat, to_incoming
from support import NOW, ROOT, cycle, message


def _telethon_available() -> bool:
    try:
        import telethon  # noqa: F401
    except ImportError:
        return False
    return True


class FakeClient:
    def __init__(self, authorized: bool) -> None:
        self.authorized = authorized
        self.started = False
        self.connected = False
        self.connect_called = False
        self.disconnected = False

    def is_connected(self) -> bool:
        return self.connected and not self.disconnected

    async def connect(self) -> None:
        self.connect_called = True
        self.connected = True

    async def start(self) -> None:
        self.started = True

    async def is_user_authorized(self) -> bool:
        return self.authorized

    async def disconnect(self) -> None:
        self.disconnected = True
        self.connected = False


class CliTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)
        self.db = self.dir / "state.sqlite"
        self.output = self.dir / "digest.json"

    def test_login_refuses_a_noninteractive_caller(self):
        with patch.dict(os.environ, {}, clear=True):
            with patch("sys.stderr", io.StringIO()):
                code = main(["login", "--session", str(self.dir / "anon")], stdin_isatty=False, stdout_isatty=True)
        self.assertEqual(code, 2)

    def test_login_does_not_start_when_credentials_are_missing(self):
        with patch.dict(os.environ, {}, clear=True):
            with patch("vacancy_digest.cli.interactive_login") as login:
                stderr = io.StringIO()
                with patch("sys.stderr", stderr):
                    code = main(
                        ["login", "--session", str(self.dir / "anon")],
                        stdin_isatty=True,
                        stdout_isatty=True,
                    )
        self.assertEqual(code, 2)
        login.assert_not_called()
        self.assertNotIn("API_HASH", stderr.getvalue())

    def test_check_does_not_call_start_when_unauthorized(self):
        fake = FakeClient(authorized=False)
        with patch.dict(os.environ, {"API_ID": "1", "API_HASH": "hash"}, clear=True):
            with patch("vacancy_digest.cli.build_client", return_value=fake):
                with patch("sys.stderr", io.StringIO()):
                    code = main(["check", "--session", str(self.dir / "anon")])
        self.assertEqual(code, 2)
        self.assertTrue(fake.connect_called)
        self.assertTrue(fake.disconnected)
        self.assertFalse(fake.started)
        self.assertFalse((self.dir / "anon.session").exists())

    def test_digest_does_not_call_start_when_unauthorized(self):
        fake = FakeClient(authorized=False)
        with patch.dict(os.environ, {"API_ID": "1", "API_HASH": "hash"}, clear=True):
            with patch("vacancy_digest.cli.build_client", return_value=fake):
                with patch("sys.stderr", io.StringIO()):
                    code = main(
                        [
                            "digest",
                            "--session",
                            str(self.dir / "anon"),
                            "--state",
                            str(self.db),
                            "--output",
                            str(self.output),
                        ]
                    )
        self.assertEqual(code, 2)
        self.assertFalse(fake.started)
        self.assertFalse(self.output.exists())

    def test_replay_does_not_need_credentials_or_telegram(self):
        prepared = cycle(self.db, [message(9, "пост #вакансия DevOps")], output=self.output)
        with patch.dict(os.environ, {}, clear=True):
            with patch("vacancy_digest.cli.build_client", side_effect=AssertionError("network")):
                stderr = io.StringIO()
                with patch("sys.stderr", stderr):
                    code = main(
                        ["digest", "--state", str(self.db), "--output", str(self.output)]
                    )
        self.assertEqual(code, 0)
        self.assertIn("mode=replay", stderr.getvalue())
        self.assertEqual(self.output.read_bytes(), prepared.raw)

    def test_ack_mismatch_is_a_failed_command(self):
        prepared = cycle(self.db, [message(9)], output=self.output)
        stdout = io.StringIO()
        with patch("sys.stdout", stdout), patch("sys.stderr", io.StringIO()):
            code = main(["ack", "--state", str(self.db), "--digest-id", "other"])
        self.assertEqual(code, 1)
        payload = json.loads(stdout.getvalue())
        self.assertFalse(payload["acked"])
        self.assertEqual(payload["digest_id"], prepared.payload["digest_id"])

    def test_status_does_not_print_message_text(self):
        cycle(self.db, [message(9, "секретныйтекст #вакансия DevOps")], output=self.output)
        stdout = io.StringIO()
        with patch("sys.stdout", stdout), patch("sys.stderr", io.StringIO()):
            code = main(["status", "--state", str(self.db)])
        self.assertEqual(code, 0)
        self.assertNotIn("секретныйтекст", stdout.getvalue())
        self.assertIn("pending_digest_id", stdout.getvalue())

    def test_credential_errors_do_not_echo_secrets(self):
        secret = "deadbeef-secret-hash"
        with self.assertRaises(ConfigError) as caught:
            load_api_credentials({"API_ID": secret, "API_HASH": "hash"})
        self.assertNotIn(secret, str(caught.exception))
        with self.assertRaises(ConfigError) as caught:
            load_api_credentials({"API_HASH": secret})
        self.assertNotIn(secret, str(caught.exception))

    def test_config_overrides_and_hides_values_of_unknown_keys(self):
        secret = "should-not-appear-in-the-error"
        bad = self.dir / "bad.json"
        bad.write_text(json.dumps({"api_hash": secret}), encoding="utf-8")
        with self.assertRaises(ConfigError) as caught:
            load_config_file(bad)
        self.assertNotIn(secret, str(caught.exception))

        path = self.dir / "config.json"
        path.write_text(
            json.dumps(
                {
                    "chat_id": 2941121338,
                    "session": "from-file",
                    "hashtags": ["работа"],
                    "role_patterns": [r"\bdata\s+engineers?\b"],
                    "extra_role_patterns": [],
                    "exclude_patterns": [],
                }
            ),
            encoding="utf-8",
        )
        settings = resolve_settings(
            argparse.Namespace(
                config=path,
                session="from-cli",
                chat_id=-1001234567890,
                lookback_hours=None,
                timezone=None,
                state_path=None,
                output_path=None,
                max_messages=None,
                flood_wait_max_seconds=None,
                stdout=False,
            ),
            {"SESSION": "from-env"},
        )
        self.assertEqual(settings.session, "from-cli")
        self.assertEqual(settings.chat_id, -1001234567890)
        filters = compile_filters(
            hashtags=settings.hashtags,
            role_patterns=settings.role_patterns,
            extra_role_patterns=settings.extra_role_patterns,
            exclude_patterns=settings.exclude_patterns,
        )
        self.assertFalse(match_text("#вакансия DevOps", filters).ok)
        self.assertTrue(match_text("#работа data engineer", filters).ok)

        from_env = resolve_settings(
            argparse.Namespace(config=path, session=None),
            {"SESSION": "from-env"},
        )
        self.assertEqual(from_env.session, "from-env")

    def test_example_config_uses_the_expected_chat(self):
        settings = resolve_settings(argparse.Namespace(config=ROOT / "config.example.json"), {})
        self.assertEqual(settings.chat_id, DEFAULT_CHAT_ID)
        self.assertIsNone(settings.role_patterns)
        self.assertEqual(settings.session, "anon")
        self.assertEqual(settings.lookback_hours, 24)

    def test_history_cursor_is_not_the_example_message(self):
        kwargs = history_request_kwargs(min_id=50, not_before=NOW, max_messages=10)
        self.assertEqual(kwargs["reverse"], True)
        self.assertEqual(kwargs["min_id"], 50)
        self.assertNotIn("offset_date", kwargs)
        self.assertNotEqual(kwargs["min_id"], EXAMPLE_MESSAGE_ID)
        floor = NOW - timedelta(hours=24)
        first = history_request_kwargs(min_id=0, not_before=floor, max_messages=10)
        self.assertNotIn("min_id", first)
        self.assertEqual(first["offset_date"], floor - timedelta(seconds=1))

    def test_fetch_keeps_id_order_and_reports_a_short_page(self):
        asyncio.run(self._fetch_page())

    async def _fetch_page(self):
        pages = [
            SimpleNamespace(id=3, date=NOW, message="c", sender_id=1, reply_to=None),
            SimpleNamespace(id=1, date=NOW, message="a", sender_id=1, reply_to=None),
            SimpleNamespace(id=2, date=NOW, message="b", sender_id=1, reply_to=None),
        ]

        class Client:
            def iter_messages(self, entity, **kwargs):
                self.kwargs = kwargs

                async def walk():
                    for item in pages:
                        yield item

                return walk()

        client = Client()
        collected, exhausted = await fetch_messages(
            client,
            "entity",
            min_id=1,
            not_before=NOW - timedelta(hours=1),
            max_messages=10,
        )
        self.assertEqual([item.id for item in collected], [2, 3])
        self.assertTrue(exhausted)
        self.assertEqual(client.kwargs["reverse"], True)
        self.assertEqual(client.kwargs["min_id"], 1)

    def test_incoming_message_carries_a_forum_topic_only(self):
        topic = SimpleNamespace(forum_topic=True, reply_to_top_id=9, reply_to_msg_id=4)
        incoming = to_incoming(
            SimpleNamespace(id=5, date=datetime(2026, 1, 1), message="text", sender_id=3, reply_to=topic)
        )
        self.assertEqual(incoming.topic_id, 9)
        self.assertEqual(incoming.date.tzinfo, timezone.utc)
        reply = SimpleNamespace(forum_topic=False, reply_to_top_id=None, reply_to_msg_id=4)
        plain = to_incoming(
            SimpleNamespace(id=6, date=NOW, message="text", sender_id=True, reply_to=reply)
        )
        self.assertIsNone(plain.topic_id)
        self.assertIsNone(plain.sender_id)

    def test_flood_wait_message_is_timezone_aware(self):
        exc = FloodWaitExceeded(90, NOW)
        self.assertIn("90", str(exc))
        self.assertTrue(exc.retry_at.isoformat().endswith("+00:00"))
        self.assertEqual(exc.retry_at, NOW + timedelta(seconds=90))

    def test_client_module_does_not_send_or_join(self):
        source = (ROOT / "vacancy_digest" / "telegram_io.py").read_text(encoding="utf-8")
        cli = (ROOT / "vacancy_digest" / "cli.py").read_text(encoding="utf-8")
        self.assertEqual(source.count("await client.start()"), 1)
        for banned in (
            "send_message",
            "send_read_acknowledge",
            "forward_messages",
            "JoinChannelRequest",
            "ImportChatInviteRequest",
            "edit_message",
            "delete_messages",
        ):
            self.assertNotIn(banned, source)
            self.assertNotIn(banned, cli)
        self.assertNotIn("client.start(", cli)
        self.assertNotIn("await client.start()", cli)

    @unittest.skipUnless(_telethon_available(), "telethon is not installed")
    def test_build_client_uses_the_requested_constructor(self):
        with patch.dict(os.environ, {"TELEGRAM_PROXY_URL": ""}, clear=False):
            with patch("telethon.TelegramClient") as client_cls:
                from vacancy_digest.telegram_io import build_client

                build_client("anon", 123, "hash", 60)
        client_cls.assert_called_once_with(
            "anon",
            123,
            "hash",
            system_version="4.16.30-vxCUSTOM",
            flood_sleep_threshold=60,
            receive_updates=False,
        )

    @unittest.skipUnless(_telethon_available(), "telethon is not installed")
    def test_qr_client_keeps_update_delivery(self):
        with patch.dict(os.environ, {"TELEGRAM_PROXY_URL": ""}, clear=False):
            with patch("telethon.TelegramClient") as client_cls:
                from vacancy_digest.telegram_io import build_client

                build_client("anon", 123, "hash", 60, receive_updates=True)
        self.assertTrue(client_cls.call_args.kwargs["receive_updates"])
        self.assertEqual(client_cls.call_args.kwargs["system_version"], "4.16.30-vxCUSTOM")

    @unittest.skipUnless(_telethon_available(), "telethon is not installed")
    def test_build_client_passes_socks5_proxy_with_remote_dns(self):
        with patch.dict(
            os.environ,
            {"TELEGRAM_PROXY_URL": "socks5://user:s3cret@127.0.0.1:10818"},
            clear=False,
        ):
            with patch("telethon.TelegramClient") as client_cls:
                from vacancy_digest.telegram_io import build_client

                build_client("anon", 123, "hash", 60)
        client_cls.assert_called_once_with(
            "anon",
            123,
            "hash",
            system_version="4.16.30-vxCUSTOM",
            flood_sleep_threshold=60,
            receive_updates=False,
            proxy=("socks5", "127.0.0.1", 10818, True, "user", "s3cret"),
        )
        self.assertNotIn("socks5://", repr(client_cls.call_args))

    @unittest.skipUnless(_telethon_available(), "telethon is not installed")
    def test_resolve_falls_back_to_get_dialogs_without_joining(self):
        asyncio.run(self._resolve())

    async def _resolve(self):
        class Cached:
            async def get_entity(self, chat_id):
                return "cached"

            async def get_dialogs(self):
                raise AssertionError("dialogs should not be listed")

        self.assertEqual(await resolve_chat(Cached(), DEFAULT_CHAT_ID), "cached")

        class Listed:
            def __init__(self):
                self.dialogs = 0

            async def get_entity(self, chat_id):
                raise ValueError("not in cache")

            async def get_dialogs(self):
                self.dialogs += 1
                return [
                    SimpleNamespace(id=DEFAULT_CHAT_ID, entity="entity", title="secret-title"),
                ]

        listed = Listed()
        self.assertEqual(await resolve_chat(listed, DEFAULT_CHAT_ID), "entity")
        self.assertEqual(listed.dialogs, 1)

        class Missing(Listed):
            async def get_dialogs(self):
                return [SimpleNamespace(id=1, entity="other", title="secret-title")]

        with self.assertRaises(ChatNotFound) as caught:
            await resolve_chat(Missing(), DEFAULT_CHAT_ID)
        self.assertNotIn("secret-title", str(caught.exception))
        self.assertIn("не вступает", str(caught.exception))


if __name__ == "__main__":
    unittest.main()
