"""Telegram access. Login is the only call that may prompt.

Allowed network operations: connect, is_user_authorized, start (login only),
get_me, get_entity, get_dialogs, iter_messages, disconnect.
This module does not send, join, invite, edit, delete, or mark messages read.
"""

from __future__ import annotations

import logging
import sys
from datetime import datetime, timezone

from vacancy_digest.errors import ChatNotFound, FloodWaitExceeded, NotAuthorized
from vacancy_digest.models import IncomingMessage, ensure_aware, topic_id_from_reply
from vacancy_digest.pipeline import history_request_kwargs
from vacancy_digest.proxy import proxy_from_env

SYSTEM_VERSION = "4.16.30-vxCUSTOM"


def build_client(
    session: str,
    api_id: int,
    api_hash: str,
    flood_wait_max_seconds: int,
    *,
    receive_updates: bool = False,
):
    """Construct the user-requested client. Does not connect and does not log in.

    One-shot reads keep updates off. QR login passes receive_updates=True,
    which is Telethon's own default, because the scan arrives as an update.
    """

    proxy = proxy_from_env()
    logging.getLogger("telethon").setLevel(logging.WARNING)
    from telethon import TelegramClient

    kwargs = {
        "system_version": SYSTEM_VERSION,
        "flood_sleep_threshold": flood_wait_max_seconds,
        "receive_updates": receive_updates,
    }
    if proxy is not None:
        kwargs["proxy"] = proxy
    return TelegramClient(session, api_id, api_hash, **kwargs)


async def interactive_login(session: str, flood_wait_max_seconds: int) -> None:
    """The only function that calls start(), which may ask for phone, code, and 2FA."""

    import os

    api_id = int(os.environ["API_ID"])
    api_hash = os.environ["API_HASH"]
    client = build_client(session, api_id, api_hash, flood_wait_max_seconds)
    try:
        await client.start()
        me = await client.get_me()
    finally:
        if client.is_connected():
            await client.disconnect()
    user_id = getattr(me, "id", None)
    if not isinstance(user_id, int):
        raise NotAuthorized(
            "Сессия не авторизована. Интерактивный вход: python -m vacancy_digest login"
        )
    print(f"Авторизация сохранена. user_id={user_id}", file=sys.stderr)


async def interactive_qr_login(session: str, flood_wait_max_seconds: int, total_seconds: float) -> None:
    """QR login: connect, qr_login, wait, recreate on expiry, then 2FA if needed."""

    import getpass
    import os

    from vacancy_digest.qr_login import clear_qr, drive_qr_login, login_via_qr, render_qr, silence_login_url_logs

    silence_login_url_logs()
    api_id = int(os.environ["API_ID"])
    api_hash = os.environ["API_HASH"]
    client = build_client(
        session,
        api_id,
        api_hash,
        flood_wait_max_seconds,
        receive_updates=True,
    )
    from telethon.errors import FloodWaitError, PasswordHashInvalidError, SessionPasswordNeededError

    async def sign_in(password: str) -> None:
        await client.sign_in(password=password)

    async def drive(qr) -> None:
        await drive_qr_login(
            qr,
            display=lambda url: render_qr(url, sys.stdout),
            sign_in=sign_in,
            read_password=lambda: getpass.getpass("Пароль двухэтапной проверки Telegram: "),
            password_error=SessionPasswordNeededError,
            invalid_password_error=PasswordHashInvalidError,
            total_seconds=total_seconds,
            clear=lambda: clear_qr(sys.stdout),
        )

    try:
        me = await login_via_qr(client, drive=drive, disconnect=lambda: _disconnect(client))
    except FloodWaitError as exc:
        raise FloodWaitExceeded(int(exc.seconds), datetime.now(timezone.utc)) from None
    _report_user(me)


def _report_user(me) -> None:
    user_id = getattr(me, "id", None)
    if not isinstance(user_id, int):
        raise NotAuthorized(
            "Сессия не авторизована. Интерактивный вход: python -m vacancy_digest login --qr"
        )
    print(f"Авторизация сохранена. user_id={user_id}", file=sys.stderr)


async def _disconnect(client) -> None:
    try:
        if client.is_connected():
            await client.disconnect()
    except Exception:
        return


async def ensure_connected_authorized(client) -> None:
    """Connect for a read. Refuse when login would otherwise prompt."""

    await client.connect()
    authorized = await client.is_user_authorized()
    if not authorized:
        if client.is_connected():
            await client.disconnect()
        raise NotAuthorized(
            "Сессия не авторизована. Интерактивный вход: python -m vacancy_digest login"
        )


async def resolve_chat(client, chat_id: int):
    """Resolve a chat the account already has. Never joins."""

    from telethon.errors import (
        ChannelInvalidError,
        ChannelPrivateError,
        FloodWaitError,
        PeerIdInvalidError,
    )

    try:
        return await client.get_entity(chat_id)
    except FloodWaitError:
        raise
    except (ValueError, TypeError, ChannelInvalidError, ChannelPrivateError, PeerIdInvalidError):
        pass

    try:
        dialogs = await client.get_dialogs()
    except FloodWaitError:
        raise
    for dialog in dialogs:
        if getattr(dialog, "id", None) != chat_id:
            continue
        entity = getattr(dialog, "entity", None)
        if entity is not None:
            return entity
    raise ChatNotFound(
        f"Чат {chat_id} не найден среди диалогов. Скрипт не вступает в чаты и ничего не отправляет. "
        "Нужен аккаунт, который уже состоит в чате."
    )


async def fetch_messages(client, entity, *, min_id: int, not_before: datetime, max_messages: int):
    """Read a chronological page. The caller checkpoints only after a full successful read."""

    kwargs = history_request_kwargs(min_id=min_id, not_before=not_before, max_messages=max_messages)
    collected: list[IncomingMessage] = []
    yielded = 0
    async for message in client.iter_messages(entity, **kwargs):
        yielded += 1
        incoming = to_incoming(message)
        if incoming is not None and incoming.id > min_id:
            collected.append(incoming)
        if yielded >= max_messages:
            break
    collected.sort(key=lambda item: item.id)
    exhausted = yielded < max_messages
    return collected, exhausted


async def read_new_messages(client, chat_id: int, *, min_id: int, not_before: datetime, max_messages: int):
    from telethon.errors import FloodWaitError

    try:
        entity = await resolve_chat(client, chat_id)
        return await fetch_messages(
            client,
            entity,
            min_id=min_id,
            not_before=not_before,
            max_messages=max_messages,
        )
    except FloodWaitError as exc:
        raise FloodWaitExceeded(int(exc.seconds), datetime.now(timezone.utc)) from None


def to_incoming(message: object) -> IncomingMessage | None:
    message_id = getattr(message, "id", None)
    if isinstance(message_id, bool) or not isinstance(message_id, int) or message_id <= 0:
        return None
    raw_date = getattr(message, "date", None)
    if not isinstance(raw_date, datetime):
        raw_date = datetime(1970, 1, 1, tzinfo=timezone.utc)
    text = getattr(message, "message", None)
    if not isinstance(text, str):
        text = ""
    sender = getattr(message, "sender_id", None)
    if isinstance(sender, bool) or not isinstance(sender, int):
        sender = None
    return IncomingMessage(
        id=message_id,
        date=ensure_aware(raw_date),
        text=text,
        sender_id=sender,
        topic_id=topic_id_from_reply(getattr(message, "reply_to", None)),
    )
