import asyncio
import io
import logging
import os
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.cli import format_unexpected_error, main
from vacancy_digest.errors import ConfigError, QrExpired, StateError
from vacancy_digest.qr_login import (
    QR_INSTRUCTIONS,
    _DropLoginUrl,
    drive_qr_login,
    login_via_qr,
    make_sigint_handler,
    render_qr,
    render_square,
)
from vacancy_digest.session_lock import SessionLock


class PasswordNeeded(Exception):
    pass


class BadPassword(Exception):
    pass


def _qr(steps, token="SECRETTOKEN"):
    class QR:
        def __init__(self):
            self.steps = list(steps)
            self.recreates = 0
            self.url = f"tg://login?token={token}"
            self.expires = datetime.now(timezone.utc) + timedelta(seconds=30)
            self.timeouts = []

        async def wait(self, timeout):
            self.timeouts.append(timeout)
            step = self.steps.pop(0)
            if step == "timeout":
                raise TimeoutError
            if step == "password":
                raise PasswordNeeded
            if step == "cancel":
                raise KeyboardInterrupt
            return step

        async def recreate(self):
            self.recreates += 1
            self.url = f"tg://login?token={token}-next"
            self.expires = datetime.now(timezone.utc) + timedelta(seconds=30)

    return QR()


class QrLoginTests(unittest.TestCase):
    def test_square_blocks_use_one_column_per_module(self):
        text = render_square([[True, False], [False, True]])
        self.assertEqual(text, "▀▄\n")
        self.assertNotIn("http", text)

    def test_expiry_recreates_then_completes_without_printing_the_token(self):
        qr = _qr(["timeout", "ok"])
        shown = []
        stream = io.StringIO()

        def display(url):
            shown.append(url)
            stream.write("QR\n")

        result = asyncio.run(
            drive_qr_login(
                qr,
                display=display,
                sign_in=self._unused_sign_in,
                read_password=self._unused_password,
                password_error=PasswordNeeded,
                total_seconds=60,
                max_codes=4,
            )
        )
        self.assertEqual(result, "ok")
        self.assertEqual(qr.recreates, 1)
        self.assertEqual(len(shown), 2)
        self.assertNotIn("SECRETTOKEN", stream.getvalue())

    def test_password_prompt_is_not_echoed(self):
        qr = _qr(["password"])
        seen = []
        stream = io.StringIO()

        async def sign_in(password):
            seen.append(password)
            if password != "right-secret":
                raise BadPassword

        asyncio.run(
            drive_qr_login(
                qr,
                display=lambda url: stream.write("QR\n"),
                sign_in=sign_in,
                read_password=iter(["wrong-secret", "right-secret"]).__next__,
                password_error=PasswordNeeded,
                invalid_password_error=BadPassword,
                total_seconds=60,
            )
        )
        self.assertEqual(seen, ["wrong-secret", "right-secret"])
        self.assertNotIn("wrong-secret", stream.getvalue())
        self.assertNotIn("right-secret", stream.getvalue())
        self.assertNotIn("SECRETTOKEN", stream.getvalue())

    def test_deadline_stops_and_does_not_claim_the_session_was_removed(self):
        qr = _qr(["timeout", "timeout", "timeout"])
        with self.assertRaises(QrExpired) as caught:
            asyncio.run(
                drive_qr_login(
                    qr,
                    display=lambda url: None,
                    sign_in=self._unused_sign_in,
                    read_password=self._unused_password,
                    password_error=PasswordNeeded,
                    total_seconds=60,
                    max_codes=1,
                )
            )
        self.assertIn("не удалён", str(caught.exception))
        self.assertEqual(qr.recreates, 0)

    def test_interrupt_clears_the_drawing(self):
        qr = _qr(["cancel"])
        cleared = []
        with self.assertRaises(KeyboardInterrupt):
            asyncio.run(
                drive_qr_login(
                    qr,
                    display=lambda url: None,
                    sign_in=self._unused_sign_in,
                    read_password=self._unused_password,
                    password_error=PasswordNeeded,
                    clear=lambda: cleared.append("cleared"),
                )
            )
        self.assertEqual(cleared, ["cleared"])

    def test_connect_happens_before_qr_and_an_existing_login_skips_it(self):
        asyncio.run(self._order())

    async def _order(self):
        class Client:
            def __init__(self, authorized):
                self.authorized = authorized
                self.events = []

            async def connect(self):
                self.events.append("connect")

            async def is_user_authorized(self):
                self.events.append("authorized")
                return self.authorized

            async def qr_login(self):
                self.events.append("qr")
                return _qr(["ok"])

            async def get_me(self):
                self.events.append("me")
                return SimpleNamespace(id=9)

            async def disconnect(self):
                self.events.append("disconnect")

        fresh = Client(False)

        async def drive(qr):
            fresh.events.append("drive")
            await qr.wait(timeout=1)

        me = await login_via_qr(fresh, drive=drive, disconnect=fresh.disconnect)
        self.assertEqual(me.id, 9)
        self.assertEqual(fresh.events, ["connect", "authorized", "qr", "drive", "me", "disconnect"])

        ready = Client(True)
        await login_via_qr(ready, drive=drive, disconnect=ready.disconnect)
        self.assertEqual(ready.events, ["connect", "authorized", "me", "disconnect"])

    def test_second_ctrl_c_exits_without_a_traceback(self):
        codes = []
        handler = make_sigint_handler(lambda code: codes.append(code))
        with self.assertRaises(KeyboardInterrupt):
            handler(2, None)
        handler(2, None)
        self.assertEqual(codes, [130])

    def test_log_filter_drops_login_url(self):
        record = logging.LogRecord("telethon", logging.INFO, __file__, 1, "got %s", ("tg://login?token=SECRETTOKEN",), None)
        self.assertTrue(_DropLoginUrl().filter(record))
        self.assertNotIn("SECRETTOKEN", record.getMessage())

    def test_instructions_do_not_invent_a_menu_path(self):
        self.assertIn("уже вошли", QR_INSTRUCTIONS)
        self.assertNotIn("Устройства", QR_INSTRUCTIONS)
        self.assertNotIn("token", QR_INSTRUCTIONS)

    def test_render_does_not_write_the_login_url(self):
        try:
            import qrcode  # noqa: F401
        except ImportError:
            self.skipTest("qrcode is not installed")
        stream = io.StringIO()
        render_qr("tg://login?token=SECRETTOKEN", stream)
        text = stream.getvalue()
        self.assertNotIn("SECRETTOKEN", text)
        self.assertNotIn("tg://", text)
        self.assertIn("█", text)
        self.assertIn("Откройте Telegram", text)

    def test_session_lock_refuses_a_second_process_and_keeps_the_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            session = str(Path(tmp) / "anon")
            Path(session + ".session").write_bytes(b"keep-session")
            with SessionLock(session):
                with self.assertRaises(StateError) as caught:
                    with SessionLock(session):
                        pass
            self.assertIn("не удалён", str(caught.exception))
            self.assertEqual(Path(session + ".session").read_bytes(), b"keep-session")

    def test_cli_qr_is_separate_from_phone_login(self):
        with tempfile.TemporaryDirectory() as tmp:
            session = str(Path(tmp) / "anon")
            env = {"API_ID": "1", "API_HASH": "not-a-real-hash"}

            async def qr_login(*args, **kwargs):
                qr_login.called = True

            async def phone_login(*args, **kwargs):
                phone_login.called = True

            qr_login.called = False
            phone_login.called = False
            with patch.dict(os.environ, env, clear=True):
                with patch("vacancy_digest.cli.interactive_qr_login", qr_login):
                    with patch("vacancy_digest.cli.interactive_login", phone_login):
                        with patch("sys.stderr", io.StringIO()) as err:
                            code = main(
                                ["login", "--qr", "--session", session],
                                stdin_isatty=True,
                                stdout_isatty=True,
                            )
            self.assertEqual(code, 0)
            self.assertTrue(qr_login.called)
            self.assertFalse(phone_login.called)
            self.assertNotIn("not-a-real-hash", err.getvalue())
            self.assertNotIn("SECRETTOKEN", err.getvalue())

    def test_busy_session_is_reported_without_starting_login(self):
        with tempfile.TemporaryDirectory() as tmp:
            session = str(Path(tmp) / "anon")
            Path(session + ".session").write_bytes(b"keep-session")
            env = {"API_ID": "1", "API_HASH": "not-a-real-hash"}
            with SessionLock(session):
                with patch.dict(os.environ, env, clear=True):
                    with patch("vacancy_digest.cli.interactive_qr_login", self._forbid):
                        with patch("sys.stderr", io.StringIO()) as err:
                            code = main(
                                ["login", "--qr", "--session", session],
                                stdin_isatty=True,
                                stdout_isatty=True,
                            )
            self.assertEqual(code, 1)
            self.assertIn("не удалён", err.getvalue())
            self.assertNotIn("not-a-real-hash", err.getvalue())
            self.assertEqual(Path(session + ".session").read_bytes(), b"keep-session")

    async def _unused_sign_in(self, password):
        raise AssertionError(password)

    def _unused_password(self):
        raise AssertionError("password")

    def _forbid(self, *args, **kwargs):
        raise AssertionError("login started")

    def test_real_telethon_success_response_is_not_a_new_qr(self):
        try:
            from types import SimpleNamespace

            from telethon.tl.custom.qrlogin import QRLogin
            from telethon.tl.types import User
            from telethon.tl.types.auth import Authorization, LoginToken, LoginTokenMigrateTo, LoginTokenSuccess
        except ImportError:
            self.skipTest("telethon is not installed")

        client = SimpleNamespace(api_id=1, api_hash="x")
        accepted = QRLogin(client, [])
        accepted._resp = LoginTokenSuccess(Authorization(User(id=42, bot=False, access_hash=1)))
        shown = []
        result = asyncio.run(
            drive_qr_login(
                accepted,
                display=lambda url: shown.append(url),
                sign_in=self._unused_sign_in,
                read_password=self._unused_password,
                password_error=PasswordNeeded,
                total_seconds=60,
            )
        )
        self.assertEqual(result, "ok")
        self.assertEqual(shown, [])

        try:
            accepted.url
        except AttributeError as exc:
            line = format_unexpected_error(exc)
        self.assertIn("token", line)
        self.assertIn("LoginTokenSuccess", line)
        self.assertNotIn("tg://", line)
        self.assertNotIn("api_hash", line)

        migrate = QRLogin(client, [])
        migrate._resp = LoginTokenMigrateTo(dc_id=2, token=b"\x01\x02")
        migrate_shown = []

        async def wait(timeout):
            migrate_shown.append(("wait", timeout > 0))

        migrate.wait = wait
        asyncio.run(
            drive_qr_login(
                migrate,
                display=lambda url: migrate_shown.append("qr"),
                sign_in=self._unused_sign_in,
                read_password=self._unused_password,
                password_error=PasswordNeeded,
                total_seconds=60,
            )
        )
        self.assertIn("qr", migrate_shown)

        pending = QRLogin(client, [])
        pending._resp = LoginToken(
            expires=datetime.now(timezone.utc) + timedelta(seconds=20),
            token=b"\x03",
        )

        async def pending_wait(timeout):
            return "ok"

        pending.wait = pending_wait
        asyncio.run(
            drive_qr_login(
                pending,
                display=lambda url: None,
                sign_in=self._unused_sign_in,
                read_password=self._unused_password,
                password_error=PasswordNeeded,
                total_seconds=60,
            )
        )


if __name__ == "__main__":
    unittest.main()
