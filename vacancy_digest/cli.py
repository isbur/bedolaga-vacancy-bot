"""Command line. digest and check never log in."""

from __future__ import annotations

import argparse
import asyncio
import io
import json
import os
import re
import signal
import sys
import traceback
from datetime import datetime, timezone
from pathlib import Path

from vacancy_digest import __version__
from vacancy_digest.config import load_api_credentials, resolve_settings
from vacancy_digest.errors import (
    ChatNotFound,
    ConfigError,
    FloodWaitExceeded,
    NotAuthorized,
    StateError,
    TerminalRequired,
)
from vacancy_digest.filters import compile_filters
from vacancy_digest.pipeline import run_cycle, summary_line
from vacancy_digest.qr_login import make_sigint_handler
from vacancy_digest.session_lock import SessionLock
from vacancy_digest.state import StateStore
from vacancy_digest.telegram_io import (
    build_client,
    ensure_connected_authorized,
    interactive_login,
    interactive_qr_login,
    read_new_messages,
    resolve_chat,
)


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="python -m vacancy_digest",
        description=(
            "Одноразовый read-only дайджест вакансий DevOps из одного чата Telegram. "
            "В Telegram ничего не отправляет."
        ),
    )
    parser.add_argument("--version", action="version", version=__version__)
    sub = parser.add_subparsers(dest="command", required=True)

    login = sub.add_parser("login", help="интерактивный вход в свой аккаунт")
    _add_session(login)
    _add_flood(login)
    login.add_argument("--qr", action="store_true", help="вход по QR вместо телефона и кода")
    login.add_argument("--qr-timeout", dest="qr_timeout", type=int, default=180)
    login.set_defaults(handler=_cmd_login)

    check = sub.add_parser("check", help="проверить сессию и чат, не спрашивая телефон")
    _add_config_args(check)
    check.set_defaults(handler=_cmd_check)

    digest = sub.add_parser("digest", help="один проход: JSON-файл и checkpoint")
    _add_config_args(digest)
    digest.add_argument("--state", dest="state_path", default=None)
    digest.add_argument("--output", dest="output_path", default=None)
    digest.add_argument("--lookback-hours", dest="lookback_hours", type=int, default=None)
    digest.add_argument("--max-messages", dest="max_messages", type=int, default=None)
    digest.add_argument("--timezone", default=None)
    digest.add_argument("--stdout", action="store_true")
    digest.set_defaults(handler=_cmd_digest)

    ack = sub.add_parser("ack", help="подтвердить, что текущий дайджест доставлен")
    ack.add_argument("--config", type=Path, default=None)
    ack.add_argument("--state", dest="state_path", default=None)
    ack.add_argument("--digest-id", dest="digest_id", default=None)
    ack.set_defaults(handler=_cmd_ack)

    status = sub.add_parser("status", help="показать локальный checkpoint без сети")
    status.add_argument("--config", type=Path, default=None)
    status.add_argument("--state", dest="state_path", default=None)
    status.set_defaults(handler=_cmd_status)
    return parser


def main(
    argv: list[str] | None = None,
    *,
    stdin_isatty: bool | None = None,
    stdout_isatty: bool | None = None,
) -> int:
    if stdin_isatty is None:
        stdin_isatty = sys.stdin.isatty()
    if stdout_isatty is None:
        stdout_isatty = sys.stdout.isatty()
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return int(args.handler(args, stdin_isatty=stdin_isatty, stdout_isatty=stdout_isatty))
    except (ConfigError, NotAuthorized, TerminalRequired) as exc:
        print(str(exc), file=sys.stderr)
        return 2
    except FloodWaitExceeded as exc:
        print(str(exc), file=sys.stderr)
        return 3
    except ChatNotFound as exc:
        print(str(exc), file=sys.stderr)
        return 4
    except StateError as exc:
        print(str(exc), file=sys.stderr)
        return 1
    except OSError as exc:
        detail = exc.strerror or exc.__class__.__name__
        print(f"Ошибка записи: {detail}", file=sys.stderr)
        return 1
    except BrokenPipeError:
        return 1
    except Exception as exc:
        print(format_unexpected_error(exc), file=sys.stderr)
        _maybe_trace(exc)
        return 1


def format_unexpected_error(exc: BaseException) -> str:
    """Name the missing attribute without the object, URL, or credentials."""

    if isinstance(exc, AttributeError):
        missing = getattr(exc, "name", None) or "?"
        obj = getattr(exc, "obj", None)
        owner = type(obj).__name__ if obj is not None else "?"
        return (
            f"Ошибка: AttributeError, нет атрибута {missing} у {owner} "
            f"({_traceback_location(exc)}). Сессия не удалена."
        )
    return f"Ошибка: {type(exc).__name__}"


def _traceback_location(exc: BaseException) -> str:
    frame = exc.__traceback__
    last = None
    while frame is not None:
        last = frame
        frame = frame.tb_next
    if last is None:
        return "неизвестно"
    code = last.tb_frame.f_code
    return f"{Path(code.co_filename).name}:{last.tb_lineno} {code.co_name}"


def _maybe_trace(exc: BaseException) -> None:
    if os.environ.get("VACANCY_DIGEST_TRACE") != "1":
        return
    buffer = io.StringIO()
    traceback.print_exception(type(exc), exc, exc.__traceback__, file=buffer)
    print(_redact_secrets(buffer.getvalue()), file=sys.stderr)


def _redact_secrets(text: str) -> str:
    text = re.sub(r"tg://login\?token=\S+", "tg://login?token=<redacted>", text)
    text = re.sub(r"(?i)(api[_-]?hash|api[_-]?id|password|token)\s*[:=]\s*\S+", r"\1=<redacted>", text)
    return text


def _cmd_login(args, *, stdin_isatty: bool, stdout_isatty: bool) -> int:
    if not stdin_isatty or not stdout_isatty:
        raise TerminalRequired(
            "Команда login только для интерактивного терминала. "
            "Планировщик не должен её вызывать: она запросила бы телефон и код."
        )
    load_api_credentials()
    settings = resolve_settings(args)
    with SessionLock(settings.session):
        if getattr(args, "qr", False):
            timeout = getattr(args, "qr_timeout", 180)
            if not isinstance(timeout, int) or isinstance(timeout, bool) or timeout < 30 or timeout > 600:
                raise ConfigError("--qr-timeout должен быть от 30 до 600 секунд")
            return _run_login(
                interactive_qr_login(settings.session, settings.flood_wait_max_seconds, timeout)
            )
        return _run_login(interactive_login(settings.session, settings.flood_wait_max_seconds))


def _run_login(coro) -> int:
    previous = signal.getsignal(signal.SIGINT)
    signal.signal(signal.SIGINT, make_sigint_handler(os._exit))
    try:
        try:
            asyncio.run(coro)
        except KeyboardInterrupt:
            print("Вход прерван.", file=sys.stderr)
            return 130
        return 0
    finally:
        signal.signal(signal.SIGINT, previous)


def _cmd_check(args, **_ignored) -> int:
    settings = resolve_settings(args)
    api_id, api_hash = load_api_credentials()
    asyncio.run(_check(settings, api_id, api_hash))
    print(
        f"Сессия авторизована, чат {settings.chat_id} доступен для чтения.",
        file=sys.stderr,
    )
    return 0


def _cmd_digest(args, **_ignored) -> int:
    settings = resolve_settings(args)
    now = datetime.now(timezone.utc)
    with StateStore(settings.state_path) as state:
        if state.get_pending() is not None:
            result = run_cycle(
                state,
                (),
                now=now,
                lookback_hours=settings.lookback_hours,
                chat_id=settings.chat_id,
                output_path=settings.output_path,
                timezone_name=settings.timezone,
                max_messages=settings.max_messages,
            )
        else:
            api_id, api_hash = load_api_credentials()
            filters = _filters(settings)
            result = asyncio.run(_digest_online(settings, state, now, filters, api_id, api_hash))
    print(summary_line(result), file=sys.stderr)
    if settings.stdout:
        _write_stdout(result.raw)
    return 0


def _cmd_ack(args, **_ignored) -> int:
    settings = resolve_settings(args)
    now = datetime.now(timezone.utc)
    with StateStore(settings.state_path) as state:
        result = state.ack(getattr(args, "digest_id", None), now)
    result["state_path"] = str(settings.state_path)
    print(json.dumps(result, ensure_ascii=False), file=sys.stdout)
    if result["reason"] == "digest_id_mismatch":
        return 1
    return 0


def _cmd_status(args, **_ignored) -> int:
    settings = resolve_settings(args)
    with StateStore(settings.state_path) as state:
        print(json.dumps(state.status(), ensure_ascii=False, indent=2), file=sys.stdout)
    return 0


async def _check(settings, api_id: int, api_hash: str) -> None:
    client = build_client(settings.session, api_id, api_hash, settings.flood_wait_max_seconds)
    try:
        await ensure_connected_authorized(client)
        await resolve_chat(client, settings.chat_id)
    finally:
        if client.is_connected():
            await client.disconnect()


async def _digest_online(settings, state: StateStore, now: datetime, filters, api_id: int, api_hash: str):
    client = build_client(settings.session, api_id, api_hash, settings.flood_wait_max_seconds)
    try:
        await ensure_connected_authorized(client)
        bounds = state.bounds(now, settings.lookback_hours)
        messages, exhausted = await read_new_messages(
            client,
            settings.chat_id,
            min_id=bounds.min_id,
            not_before=bounds.not_before,
            max_messages=settings.max_messages,
        )
        return run_cycle(
            state,
            messages,
            now=now,
            lookback_hours=settings.lookback_hours,
            chat_id=settings.chat_id,
            output_path=settings.output_path,
            timezone_name=settings.timezone,
            max_messages=settings.max_messages,
            history_exhausted=exhausted,
            filters=filters,
        )
    finally:
        if client.is_connected():
            await client.disconnect()


def _filters(settings):
    return compile_filters(
        hashtags=settings.hashtags,
        role_patterns=settings.role_patterns,
        extra_role_patterns=settings.extra_role_patterns,
        exclude_patterns=settings.exclude_patterns,
    )


def _write_stdout(raw: bytes) -> None:
    buffer = getattr(sys.stdout, "buffer", None)
    if buffer is not None:
        buffer.write(raw)
        buffer.flush()
        return
    sys.stdout.write(raw.decode("utf-8"))
    sys.stdout.flush()


def _add_session(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--session", default=None, help="путь сессии Telethon, по умолчанию anon")
    parser.add_argument("--config", type=Path, default=None)


def _add_flood(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--flood-wait-max", dest="flood_wait_max_seconds", type=int, default=None)


def _add_config_args(parser: argparse.ArgumentParser) -> None:
    _add_session(parser)
    parser.add_argument("--chat-id", dest="chat_id", type=int, default=None)
    _add_flood(parser)
