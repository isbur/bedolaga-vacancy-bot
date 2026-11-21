"""Terminal QR login on top of Telethon 1.46 qr_login(). The URL is never logged."""

from __future__ import annotations

import asyncio
import logging
import signal
import time
from datetime import datetime, timezone

from vacancy_digest.errors import ConfigError, QrExpired

QR_INSTRUCTIONS = (
    "Откройте Telegram там, где вы уже вошли, и отсканируйте код.\n"
    "Не пересылайте код и не копируйте из него ссылку.\n"
    "Если срок истечёт, здесь появится новый код. Прервать: Ctrl+C.\n"
)
_MAX_PASSWORD_ATTEMPTS = 3


class _NoSuchError(Exception):
    pass


def make_sigint_handler(exit_fn):
    """First Ctrl+C raises KeyboardInterrupt. The next one exits immediately."""

    state = {"again": False}

    def handler(signum, frame):
        if state["again"]:
            exit_fn(130)
            return
        state["again"] = True
        raise KeyboardInterrupt

    return handler


def render_square(matrix: list[list[bool]]) -> str:
    """One column per module. Two rows share a line so the code stays square."""

    rows = [list(row) for row in matrix]
    if not rows or not rows[0]:
        raise ConfigError("Не удалось построить QR-код в терминале.")
    width = len(rows[0])
    if len(rows) % 2:
        rows.append([False] * width)
    lines: list[str] = []
    for top, bottom in zip(rows[0::2], rows[1::2]):
        chars: list[str] = []
        for up, down in zip(top, bottom):
            if up and down:
                chars.append("█")
            elif up:
                chars.append("▀")
            elif down:
                chars.append("▄")
            else:
                chars.append(" ")
        lines.append("".join(chars))
    return "\n".join(lines) + "\n"


def render_qr(url: str, stream) -> None:
    """Draw a QR for the login URL. The URL string itself is not written."""

    try:
        matrix = _matrix(url)
        picture = render_square(matrix)
    except ConfigError:
        raise
    except Exception:
        raise ConfigError("Не удалось построить QR-код в терминале.") from None
    _prefer_utf8(stream)
    if _is_tty(stream):
        stream.write("\033[2J\033[H")
    stream.write(QR_INSTRUCTIONS)
    stream.write(picture)
    stream.flush()


def clear_qr(stream) -> None:
    if not _is_tty(stream):
        return
    try:
        stream.write("\033[2J\033[H")
        stream.flush()
    except Exception:
        return


class _DropLoginUrl(logging.Filter):
    def filter(self, record: logging.LogRecord) -> bool:
        try:
            message = record.getMessage()
        except Exception:
            return True
        if "tg://login" in message or "login?token" in message:
            record.msg = "qr login details redacted"
            record.args = ()
        return True


def silence_login_url_logs() -> None:
    logging.getLogger("telethon").addFilter(_DropLoginUrl())


async def login_via_qr(client, *, drive, disconnect) -> object:
    """connect(), then either the current user or a QR drive. Caller handles 2FA types."""

    await client.connect()
    try:
        if await client.is_user_authorized():
            return await client.get_me()
        qr = await client.qr_login()
        await drive(qr)
        return await client.get_me()
    finally:
        await disconnect()


async def drive_qr_login(
    qr,
    *,
    display,
    sign_in,
    read_password,
    password_error: type[BaseException],
    invalid_password_error: type[BaseException] | tuple[type[BaseException], ...] = (_NoSuchError,),
    total_seconds: float = 180,
    max_codes: int = 8,
    monotonic=time.monotonic,
    now=None,
    clear=None,
) -> str:
    """Show a QR, wait until it expires, then recreate it until the deadline."""

    clock = now or (lambda: datetime.now(timezone.utc))
    deadline = monotonic() + total_seconds
    shown = 0
    password_attempts = 0
    try:
        while True:
            if qr_response_kind(qr) == "accepted":
                return "ok"
            if shown >= max_codes or monotonic() >= deadline:
                raise QrExpired()
            budget = _wait_budget(qr, deadline, monotonic, clock)
            if budget <= 0:
                shown += 1
                await qr.recreate()
                continue
            try:
                login_url = qr.url
            except AttributeError:
                if qr_response_kind(qr) == "accepted":
                    return "ok"
                raise
            display(login_url)
            shown += 1
            try:
                await qr.wait(timeout=budget)
                return "ok"
            except TimeoutError:
                if shown >= max_codes or monotonic() >= deadline:
                    raise QrExpired()
                await qr.recreate()
            except password_error:
                while True:
                    password_attempts += 1
                    if password_attempts > _MAX_PASSWORD_ATTEMPTS:
                        raise ConfigError(
                            "Пароль двухэтапной проверки не подошёл. Файл сессии не удалён."
                        )
                    password = read_password()
                    if not isinstance(password, str) or password == "":
                        continue
                    try:
                        await sign_in(password)
                        return "password"
                    except invalid_password_error:
                        continue
    finally:
        if clear is not None:
            clear()


def _wait_budget(qr, deadline: float, monotonic, now) -> float:
    remaining = deadline - monotonic()
    expires = _safe_expires(qr)
    if expires is not None:
        remaining = min(remaining, (expires - now()).total_seconds())
    return remaining


def qr_response_kind(qr) -> str:
    """Classify Telethon's private login response without reading url/expires.

    LoginTokenSuccess has no token or expires. Reading QRLogin.url or
    QRLogin.expires then raises AttributeError even though Telegram has
    already accepted the login.
    """

    response = getattr(qr, "_resp", None)
    if response is None:
        return "empty"
    has_token = hasattr(response, "token")
    has_expires = hasattr(response, "expires")
    has_authorization = hasattr(response, "authorization")
    if has_authorization and not has_token:
        return "accepted"
    if has_token and not has_expires:
        return "migrate"
    if has_token and has_expires:
        return "pending"
    return "unknown"


def _safe_expires(qr):
    response = getattr(qr, "_resp", None)
    if response is None or not hasattr(response, "expires"):
        return None
    expires = response.expires
    if not isinstance(expires, datetime):
        return None
    if expires.tzinfo is None or expires.tzinfo.utcoffset(expires) is None:
        return expires.replace(tzinfo=timezone.utc)
    return expires


def _matrix(url: str) -> list[list[bool]]:
    import qrcode

    code = qrcode.QRCode(
        border=4,
        error_correction=qrcode.constants.ERROR_CORRECT_M,
    )
    code.add_data(url)
    code.make(fit=True)
    matrix = code.get_matrix() if hasattr(code, "get_matrix") else code.modules
    return [[bool(cell) for cell in row] for row in matrix]


def _prefer_utf8(stream) -> None:
    reconfigure = getattr(stream, "reconfigure", None)
    if reconfigure is None:
        return
    try:
        reconfigure(encoding="utf-8")
    except Exception:
        return


def _is_tty(stream) -> bool:
    isatty = getattr(stream, "isatty", None)
    if isatty is None:
        return False
    try:
        return bool(isatty())
    except Exception:
        return False
