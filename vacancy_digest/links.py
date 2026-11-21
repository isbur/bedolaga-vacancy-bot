"""Private-chat links of the form https://t.me/c/<internal>/<message>."""

from __future__ import annotations

import re

# The message id in this URL is an example post, not a topic and not a cursor.
DEFAULT_SOURCE_LINK = "https://t.me/c/2941121338/513068"
DEFAULT_CHAT_ID = -1002941121338
EXAMPLE_MESSAGE_ID = 513068

_PRIVATE_LINK = re.compile(
    r"(?:https?://)?t\.me/c/(?P<internal>\d+)(?:/(?P<message>\d+))?(?:[/?#].*)?$",
    re.IGNORECASE,
)


def normalize_chat_id(value: int) -> int:
    """Accept a marked id or the positive internal id used by t.me/c links."""

    if not isinstance(value, int) or isinstance(value, bool):
        raise ValueError("chat_id must be an integer")
    if value == 0:
        raise ValueError("chat_id must not be 0")
    if value > 0:
        return int("-100" + str(value))
    return value


def private_internal_id(chat_id: int) -> str:
    marked = normalize_chat_id(chat_id)
    text = str(marked)
    if not text.startswith("-100"):
        raise ValueError(f"chat {marked} is not a private supergroup/channel id")
    internal = text[4:]
    if not internal or not internal.isdigit():
        raise ValueError(f"chat {marked} has no t.me/c id")
    return internal


def message_link(chat_id: int, message_id: int) -> str:
    if not isinstance(message_id, int) or message_id <= 0:
        raise ValueError("message_id must be a positive integer")
    return f"https://t.me/c/{private_internal_id(chat_id)}/{message_id}"


def parse_private_link(url: str) -> tuple[int, int | None]:
    match = _PRIVATE_LINK.fullmatch(url.strip())
    if match is None:
        raise ValueError(f"not a t.me/c link: {url!r}")
    chat_id = normalize_chat_id(int(match.group("internal")))
    raw_message = match.group("message")
    message_id = int(raw_message) if raw_message is not None else None
    return chat_id, message_id
