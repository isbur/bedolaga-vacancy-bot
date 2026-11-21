"""Errors whose messages are safe to print (no secrets, no session data)."""

from __future__ import annotations

from datetime import datetime, timedelta


class ConfigError(Exception):
    """Invalid local configuration or missing API environment variables."""


class NotAuthorized(Exception):
    """Session is missing or not logged in. Login must not be started."""


class TerminalRequired(Exception):
    """Interactive login was invoked without a terminal."""


class QrExpired(ConfigError):
    """The QR login window ended before Telegram accepted the scan."""

    def __init__(self) -> None:
        super().__init__(
            "Время входа по QR истекло. Запустите login --qr ещё раз. Файл сессии не удалён."
        )


class ChatNotFound(Exception):
    """The chat is not available in this account's existing dialogs."""


class StateError(Exception):
    """Local checkpoint database rejected the operation."""


class FloodWaitExceeded(Exception):
    """Telegram asked us to wait longer than the configured limit."""

    def __init__(self, seconds: int, now: datetime) -> None:
        self.seconds = seconds
        self.retry_at = now + timedelta(seconds=seconds)
        super().__init__(
            f"FloodWait {seconds} с. Checkpoint не сдвинут. "
            f"Повторите после {self.retry_at.isoformat()}."
        )
