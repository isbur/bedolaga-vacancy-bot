"""Plain message records. Telethon objects stay in the network layer."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime, timezone


@dataclass(frozen=True)
class IncomingMessage:
    id: int
    date: datetime
    text: str
    sender_id: int | None = None
    topic_id: int | None = None


def ensure_aware(value: datetime) -> datetime:
    """Return an aware UTC datetime. Naive values are treated as UTC."""

    if value.tzinfo is None or value.tzinfo.utcoffset(value) is None:
        return value.replace(tzinfo=timezone.utc)
    return value.astimezone(timezone.utc)


def topic_id_from_reply(reply: object | None) -> int | None:
    """Return a forum topic id when Telegram marked the reply as a topic.

    A normal reply is not a topic. Nothing here filters messages; the value
    is only copied into the digest so the chat can be inspected later.
    """

    if reply is None:
        return None
    top_id = getattr(reply, "reply_to_top_id", None)
    message_id = getattr(reply, "reply_to_msg_id", None)
    if getattr(reply, "forum_topic", False):
        if isinstance(top_id, int):
            return top_id
        if isinstance(message_id, int):
            return message_id
        return None
    if isinstance(top_id, int):
        return top_id
    return None
