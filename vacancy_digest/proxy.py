"""Optional MTProto SOCKS5 proxy from TELEGRAM_PROXY_URL. Default is no proxy."""

from __future__ import annotations

import os
from collections.abc import Mapping
from urllib.parse import unquote, urlsplit

from vacancy_digest.errors import ConfigError

PROXY_ENV = "TELEGRAM_PROXY_URL"


def proxy_from_env(env: Mapping[str, str] | None = None) -> tuple | None:
    """Return a Telethon proxy tuple, or None when the variable is unset.

    `socks5://127.0.0.1:10818` becomes `("socks5", "127.0.0.1", 10818)`.
    Telethon 1.46 treats that tuple as SOCKS5 with remote DNS (`rdns=True`).
    A URL with userinfo becomes `("socks5", host, port, True, user, password)`
    so remote DNS stays on. The original URL is never included in errors.
    """

    source = os.environ if env is None else env
    raw = source.get(PROXY_ENV)
    if raw is None or raw.strip() == "":
        return None
    return proxy_tuple_from_url(raw.strip())


def proxy_tuple_from_url(url: str) -> tuple:
    parts = urlsplit(url)
    scheme = (parts.scheme or "").lower()
    if scheme not in {"socks5", "socks5h"}:
        raise ConfigError(
            "TELEGRAM_PROXY_URL должен быть socks5://host:port. "
            "Поддерживается удалённый DNS. Значение переменной в ошибку не выводится."
        )
    host = parts.hostname
    port = parts.port
    if not host or port is None:
        raise ConfigError(
            "TELEGRAM_PROXY_URL должен содержать host и port. "
            "Значение переменной в ошибку не выводится."
        )
    if port < 1 or port > 65535:
        raise ConfigError("TELEGRAM_PROXY_URL: port вне диапазона 1..65535.")
    username = unquote(parts.username) if parts.username else None
    password = unquote(parts.password) if parts.password else None
    if username is None and password is None:
        return ("socks5", host, port)
    return ("socks5", host, port, True, username, password)
