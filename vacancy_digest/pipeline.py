"""Build one digest, then checkpoint. Replay the pending file until ack."""

from __future__ import annotations

import json
import os
import tempfile
import uuid
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path
from zoneinfo import ZoneInfo

from vacancy_digest import __version__
from vacancy_digest.filters import CompiledFilters, match_text
from vacancy_digest.links import DEFAULT_SOURCE_LINK, EXAMPLE_MESSAGE_ID, message_link
from vacancy_digest.models import IncomingMessage, ensure_aware
from vacancy_digest.state import Bounds, PreparedDigest, StateStore

# After an empty scan, overlap a little so a message written during the request
# is still visible next time. Message ids cover every later non-empty scan.
DATE_FLOOR_SKEW = timedelta(minutes=2)

ACK_NOTE = (
    "Повторяйте этот же digest_id, пока внешняя доставка не успеет. "
    "Команду ack выполняйте только после успешной доставки. "
    "До ack новые сообщения Telegram не читаются и не пропускаются."
)
EMPTY_NOTE = (
    "Подходящих сообщений нет. Checkpoint уже сдвинут, ack не нужен. "
    "Пустой файл можно не доставлять."
)


@dataclass(frozen=True)
class CycleResult:
    mode: str
    payload: dict
    raw: bytes
    output_path: str


def atomic_write(path: Path, data: bytes) -> None:
    """Write data and replace the destination. Crash before replace keeps the old file."""

    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".digest-", suffix=".tmp", dir=path.parent)
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_path, path)
    except Exception:
        if tmp_path.exists():
            tmp_path.unlink()
        raise


def run_cycle(
    state: StateStore,
    messages: Sequence[IncomingMessage],
    *,
    now: datetime,
    lookback_hours: int,
    chat_id: int,
    output_path: Path | str,
    timezone_name: str = "UTC",
    max_messages: int = 2000,
    history_exhausted: bool = True,
    filters: CompiledFilters | None = None,
    writer: Callable[[Path, bytes], None] = atomic_write,
    digest_id_factory: Callable[[datetime], str] | None = None,
) -> CycleResult:
    """Prepare a digest or replay the one that has not been acknowledged.

    Order on a new digest: render bytes, write them atomically, then commit
    the cursor in SQLite. A crash before the commit does not move the cursor.
    A pending row is served again, byte for byte, until `ack`. Telegram is
    not consulted for that replay, so a failed external delivery is not a skip.
    """

    now = ensure_aware(now)
    output = Path(output_path)
    state.ensure_chat(chat_id)
    pending = state.get_pending()
    if pending is not None:
        _reject_foreign_pending(pending[1], chat_id)
        writer(output, pending[1])
        payload = json.loads(pending[1].decode("utf-8"))
        return CycleResult("replay", payload, pending[1], str(output))

    if filters is None:
        raise ValueError("filters are required when no digest is pending")
    zone = ZoneInfo(timezone_name)
    bounds = state.bounds(now, lookback_hours)
    examined, matched_messages, next_cursor, next_floor = _select(
        state,
        messages,
        bounds=bounds,
        max_messages=max_messages,
        now=now,
        history_exhausted=history_exhausted,
    )
    items = [
        _item(message, filters, chat_id, zone)
        for message in sorted(matched_messages, key=lambda item: (ensure_aware(item.date), item.id))
    ]
    # _item returns None when the text does not match. Keep only matches.
    kept_items = [item for item in items if item is not None]
    digest_id = (digest_id_factory or new_digest_id)(now)
    requires_ack = bool(kept_items)
    payload = {
        "schema": 1,
        "generator": "vacancy_digest",
        "generator_version": __version__,
        "telegram_writes": False,
        "digest_id": digest_id,
        "status": "pending" if requires_ack else "empty",
        "created_at": _iso(now, zone),
        "timezone": timezone_name,
        "chat_id": chat_id,
        "first_run": bounds.first_run,
        "window_not_before": _iso(bounds.not_before, zone),
        "not_before_next": _iso(next_floor, zone),
        "through_message_id": next_cursor,
        "examined_count": len(examined),
        "item_count": len(kept_items),
        "example_link": DEFAULT_SOURCE_LINK,
        "example_message_id": EXAMPLE_MESSAGE_ID,
        "example_message_is_not_offset": True,
        "topic_filter": None,
        "items": kept_items,
        "delivery": _delivery(requires_ack, state.path),
    }
    raw = dump_payload(payload)
    writer(output, raw)
    prepared = PreparedDigest(
        digest_id=digest_id,
        payload=raw,
        through_message_id=next_cursor,
        examined_count=len(examined),
        item_count=len(kept_items),
        created_at=now,
        matched_ids=tuple(item["message_id"] for item in kept_items),
        processed_ids=tuple(message.id for message in examined),
        not_before_next=ensure_aware(next_floor),
    )
    try:
        state.commit_prepared(prepared, chat_id=chat_id)
    except Exception:
        # The file may already contain this attempt. Exit non-zero so a
        # scheduler does not deliver it. The next successful run replaces it.
        raise
    mode = "new" if requires_ack else "empty"
    return CycleResult(mode, payload, raw, str(output))


def summary_line(result: CycleResult) -> str:
    delivery = result.payload["delivery"]
    return (
        f"mode={result.mode} digest_id={result.payload['digest_id']} "
        f"items={result.payload['item_count']} requires_ack={int(bool(delivery['requires_ack']))} "
        f"through_message_id={result.payload['through_message_id']} "
        f"output={result.output_path}"
    )


def dump_payload(payload: dict) -> bytes:
    return (json.dumps(payload, ensure_ascii=False, indent=2) + "\n").encode("utf-8")


def new_digest_id(now: datetime) -> str:
    stamp = ensure_aware(now).strftime("%Y%m%dT%H%M%SZ")
    return f"d-{stamp}-{uuid.uuid4().hex[:8]}"


def history_request_kwargs(
    *,
    min_id: int,
    not_before: datetime,
    max_messages: int,
) -> dict[str, object]:
    """Arguments for Telethon 1.46 `iter_messages`.

    `reverse=True` walks oldest to newest. `min_id` excludes that id and
    anything older, which is the catch-up cursor. On the first run there is
    no id yet, so `offset_date` is the exclusive lower bound (one second
    before the lookback instant, so a message on the boundary is still asked for).
    """

    kwargs: dict[str, object] = {"reverse": True, "limit": max_messages}
    if min_id > 0:
        kwargs["min_id"] = min_id
    else:
        kwargs["offset_date"] = ensure_aware(not_before) - timedelta(seconds=1)
    return kwargs


def _select(
    state: StateStore,
    messages: Sequence[IncomingMessage],
    *,
    bounds: Bounds,
    max_messages: int,
    now: datetime,
    history_exhausted: bool,
) -> tuple[list[IncomingMessage], list[IncomingMessage], int, datetime]:
    eligible = [message for message in messages if message.id > bounds.min_id]
    eligible.sort(key=lambda message: message.id)
    # Walk the id space from the cursor. Cap by how many ids we are willing
    # to consume, not by how many of them match, so a quiet stretch still moves.
    chunk = eligible[:max_messages]
    already = state.processed_ids([message.id for message in chunk])
    examined: list[IncomingMessage] = []
    matched: list[IncomingMessage] = []
    for message in chunk:
        if ensure_aware(message.date) < bounds.not_before:
            examined.append(message)
            continue
        examined.append(message)
        if message.id in already:
            continue
        matched.append(message)
    if chunk:
        next_cursor = max(message.id for message in chunk)
        next_floor = bounds.not_before
    else:
        next_cursor = bounds.min_id
        # A cursor already anchors the next read. Move the date floor only when
        # the first scan truly returned nothing, so a later empty day does not
        # hide an older message id that has not been seen yet.
        if history_exhausted and bounds.min_id == 0:
            next_floor = now - DATE_FLOOR_SKEW
        else:
            next_floor = bounds.not_before
    return examined, matched, next_cursor, next_floor


def _item(
    message: IncomingMessage,
    filters: CompiledFilters,
    chat_id: int,
    zone: ZoneInfo,
) -> dict | None:
    found = match_text(message.text, filters)
    if not found.ok:
        return None
    return {
        "message_id": message.id,
        "date": _iso(message.date, zone),
        "link": message_link(chat_id, message.id),
        "text": message.text,
        "hashtags": list(found.hashtags),
        "matched_roles": list(found.roles),
        "sender_id": message.sender_id,
        "topic_id": message.topic_id,
    }


def _delivery(requires_ack: bool, state_path: Path) -> dict:
    if not requires_ack:
        return {
            "requires_ack": False,
            "replay_until_ack": False,
            "ack_command": None,
            "note": EMPTY_NOTE,
        }
    command = "python -m vacancy_digest ack --state " + _quote(str(state_path))
    return {
        "requires_ack": True,
        "replay_until_ack": True,
        "ack_command": command,
        "note": ACK_NOTE,
    }


def _iso(value: datetime, zone: ZoneInfo) -> str:
    return ensure_aware(value).astimezone(zone).isoformat()


def _quote(value: str) -> str:
    return "'" + value.replace("'", "'\"'\"'") + "'"


def _reject_foreign_pending(payload: bytes, chat_id: int) -> None:
    try:
        data = json.loads(payload.decode("utf-8"))
        pending_chat = int(data["chat_id"])
    except (UnicodeError, json.JSONDecodeError, KeyError, TypeError, ValueError) as exc:
        raise ValueError("pending digest payload is unreadable") from exc
    if pending_chat != chat_id:
        from vacancy_digest.errors import StateError

        raise StateError(
            f"Неподтверждённый дайджест относится к чату {pending_chat}, запрошен {chat_id}."
        )
