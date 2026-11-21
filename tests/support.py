"""Shared fixtures for digest tests. No network and no Telegram session."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from pathlib import Path

from vacancy_digest.filters import compile_filters
from vacancy_digest.links import DEFAULT_CHAT_ID
from vacancy_digest.models import IncomingMessage
from vacancy_digest.pipeline import atomic_write, run_cycle
from vacancy_digest.state import StateStore

NOW = datetime(2026, 11, 21, 12, 0, tzinfo=timezone.utc)
ROOT = Path(__file__).resolve().parents[1]


def default_filters():
    return compile_filters(
        hashtags=("вакансия",),
        role_patterns=None,
        extra_role_patterns=(),
        exclude_patterns=(),
    )


def message(
    message_id: int,
    text: str = "#вакансия DevOps",
    *,
    hours_ago: float = 1,
    minutes_ago: float | None = None,
    sender_id: int | None = 7,
    topic_id: int | None = None,
) -> IncomingMessage:
    if minutes_ago is None:
        date = NOW - timedelta(hours=hours_ago)
    else:
        date = NOW - timedelta(minutes=minutes_ago)
    return IncomingMessage(
        id=message_id,
        date=date,
        text=text,
        sender_id=sender_id,
        topic_id=topic_id,
    )


def cycle(db: Path, messages, **kwargs):
    output = kwargs.pop("output", db.parent / "digest.json")
    filters = kwargs.pop("filters", None) or default_filters()
    result = None
    with StateStore(db) as state:
        result = run_cycle(
            state,
            messages,
            now=kwargs.pop("now", NOW),
            lookback_hours=kwargs.pop("lookback_hours", 24),
            chat_id=kwargs.pop("chat_id", DEFAULT_CHAT_ID),
            output_path=output,
            timezone_name=kwargs.pop("timezone_name", "UTC"),
            max_messages=kwargs.pop("max_messages", 2000),
            history_exhausted=kwargs.pop("history_exhausted", True),
            filters=filters,
            writer=kwargs.pop("writer", atomic_write),
            digest_id_factory=kwargs.pop("digest_id_factory", None),
        )
    if kwargs:
        raise TypeError(f"unexpected cycle arguments: {sorted(kwargs)}")
    return result


def ack(db: Path, digest_id: str | None = None, now: datetime = NOW):
    with StateStore(db) as state:
        return state.ack(digest_id, now)
