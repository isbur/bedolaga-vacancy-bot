"""Local settings. API credentials come only from the environment."""

from __future__ import annotations

import json
import os
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from vacancy_digest.errors import ConfigError
from vacancy_digest.filters import compile_filters
from vacancy_digest.links import DEFAULT_CHAT_ID, normalize_chat_id

DEFAULT_HASHTAGS = ("вакансия",)
DEFAULT_LOOKBACK_HOURS = 24
DEFAULT_TIMEZONE = "UTC"
DEFAULT_SESSION = "anon"
DEFAULT_STATE_PATH = "state.sqlite"
DEFAULT_OUTPUT_PATH = "digest.json"
DEFAULT_MAX_MESSAGES = 2000
DEFAULT_FLOOD_WAIT_MAX_SECONDS = 60

_CONFIG_KEYS = {
    "chat_id",
    "lookback_hours",
    "timezone",
    "session",
    "state_path",
    "output_path",
    "max_messages",
    "flood_wait_max_seconds",
    "hashtags",
    "role_patterns",
    "extra_role_patterns",
    "exclude_patterns",
}


@dataclass(frozen=True)
class Settings:
    chat_id: int
    lookback_hours: int
    timezone: str
    session: str
    state_path: Path
    output_path: Path
    max_messages: int
    flood_wait_max_seconds: int
    hashtags: tuple[str, ...]
    role_patterns: tuple[str, ...] | None
    extra_role_patterns: tuple[str, ...]
    exclude_patterns: tuple[str, ...]
    stdout: bool = False


def load_api_credentials(env: Mapping[str, str] | None = None) -> tuple[int, str]:
    """Read API_ID and API_HASH. Errors never echo the hash or the raw id."""

    source = env if env is not None else os.environ
    if "API_ID" not in source:
        raise ConfigError("Не задана переменная окружения API_ID")
    if "API_HASH" not in source:
        raise ConfigError("Не задана переменная окружения API_HASH")
    raw_id = source["API_ID"]
    api_hash = source["API_HASH"]
    if not isinstance(api_hash, str) or api_hash.strip() == "":
        raise ConfigError("API_HASH пуст")
    try:
        api_id = int(raw_id)
    except (TypeError, ValueError):
        raise ConfigError("API_ID должен быть целым числом") from None
    if api_id <= 0:
        raise ConfigError("API_ID должен быть целым числом")
    return api_id, api_hash


def load_config_file(path: Path | str) -> dict:
    file_path = Path(path)
    try:
        text = file_path.read_text(encoding="utf-8")
    except OSError as exc:
        raise ConfigError(f"Не удалось прочитать конфиг: {exc.strerror or exc.__class__.__name__}") from exc
    try:
        data = json.loads(text)
    except json.JSONDecodeError as exc:
        raise ConfigError("Конфиг не является JSON") from exc
    if not isinstance(data, dict):
        raise ConfigError("Конфиг должен быть JSON-объектом")
    unknown = sorted(set(data) - _CONFIG_KEYS)
    if unknown:
        raise ConfigError("Неизвестные поля конфига: " + ", ".join(unknown))
    return data


def resolve_settings(args: object, env: Mapping[str, str] | None = None) -> Settings:
    source = env if env is not None else os.environ
    file_data: dict = {}
    config_path = getattr(args, "config", None)
    if config_path:
        file_data = load_config_file(config_path)

    chat_id = normalize_chat_id(
        _as_int(
            _pick(getattr(args, "chat_id", None), file_data, "chat_id", DEFAULT_CHAT_ID),
            "chat_id",
        )
    )
    lookback_hours = _bounded_int(
        _pick(getattr(args, "lookback_hours", None), file_data, "lookback_hours", DEFAULT_LOOKBACK_HOURS),
        "lookback_hours",
        minimum=1,
        maximum=24 * 366,
    )
    timezone_name = require_timezone(
        _as_str(
            _pick(getattr(args, "timezone", None), file_data, "timezone", DEFAULT_TIMEZONE),
            "timezone",
        )
    )

    session = _as_str(_resolve_session(args, file_data, source), "session")
    state_path = Path(
        _as_str(
            _pick(getattr(args, "state_path", None), file_data, "state_path", DEFAULT_STATE_PATH),
            "state_path",
        )
    )
    output_path = Path(
        _as_str(
            _pick(getattr(args, "output_path", None), file_data, "output_path", DEFAULT_OUTPUT_PATH),
            "output_path",
        )
    )
    max_messages = _bounded_int(
        _pick(getattr(args, "max_messages", None), file_data, "max_messages", DEFAULT_MAX_MESSAGES),
        "max_messages",
        minimum=1,
        maximum=100_000,
    )
    flood_wait_max_seconds = _bounded_int(
        _pick(
            getattr(args, "flood_wait_max_seconds", None),
            file_data,
            "flood_wait_max_seconds",
            DEFAULT_FLOOD_WAIT_MAX_SECONDS,
        ),
        "flood_wait_max_seconds",
        minimum=0,
        maximum=24 * 60 * 60,
    )
    hashtags = _as_str_tuple(
        _pick(None, file_data, "hashtags", list(DEFAULT_HASHTAGS)),
        "hashtags",
    )
    if "role_patterns" in file_data:
        role_patterns = _as_str_tuple(file_data["role_patterns"], "role_patterns", allow_none=True)
    else:
        role_patterns = None
    extra_role_patterns = _as_str_tuple(
        _pick(None, file_data, "extra_role_patterns", []),
        "extra_role_patterns",
    )
    exclude_patterns = _as_str_tuple(
        _pick(None, file_data, "exclude_patterns", []),
        "exclude_patterns",
    )
    try:
        compile_filters(
            hashtags=hashtags,
            role_patterns=role_patterns,
            extra_role_patterns=extra_role_patterns,
            exclude_patterns=exclude_patterns,
        )
    except ValueError as exc:
        raise ConfigError(str(exc)) from exc

    return Settings(
        chat_id=chat_id,
        lookback_hours=lookback_hours,
        timezone=timezone_name,
        session=session,
        state_path=state_path,
        output_path=output_path,
        max_messages=max_messages,
        flood_wait_max_seconds=flood_wait_max_seconds,
        hashtags=hashtags,
        role_patterns=role_patterns,
        extra_role_patterns=extra_role_patterns,
        exclude_patterns=exclude_patterns,
        stdout=bool(getattr(args, "stdout", False)),
    )


def _resolve_session(args: object, file_data: dict, source: Mapping[str, str]) -> object:
    """CLI, then SESSION, then the config file, then `anon`."""

    cli_session = getattr(args, "session", None)
    if cli_session is not None:
        return cli_session
    from_env = _non_empty(source.get("SESSION"))
    if from_env is not None:
        return from_env
    if file_data.get("session"):
        return file_data["session"]
    return DEFAULT_SESSION


def require_timezone(name: str) -> str:
    """Accept an IANA name. A missing tz database is not reported as an unknown name."""

    if _zone_exists(name):
        return name
    if not _zone_exists("UTC"):
        raise ConfigError(
            "База часовых поясов IANA недоступна, поэтому даже UTC не открывается. "
            "На Windows её нет в стандартной поставке Python. "
            "Установите пакет tzdata в это же окружение: pip install tzdata. "
            "После установки доступны UTC и Europe/Moscow."
        )
    raise ConfigError(
        f"Неизвестный часовой пояс: {name}. "
        "Нужно имя из базы IANA, например UTC или Europe/Moscow."
    )


def _zone_exists(name: str) -> bool:
    try:
        ZoneInfo(name)
    except ZoneInfoNotFoundError:
        return False
    return True


def _pick(cli_value: object, file_data: dict, key: str, default: object) -> object:
    if cli_value is not None:
        return cli_value
    if key in file_data and file_data[key] is not None:
        return file_data[key]
    return default


def _non_empty(value: object) -> str | None:
    if isinstance(value, str) and value.strip():
        return value
    return None


def _as_int(value: object, field: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise ConfigError(f"{field} должен быть целым числом")
    return value


def _bounded_int(value: object, field: str, *, minimum: int, maximum: int) -> int:
    number = _as_int(value, field)
    if number < minimum or number > maximum:
        raise ConfigError(f"{field} должен быть от {minimum} до {maximum}")
    return number


def _as_str(value: object, field: str) -> str:
    if not isinstance(value, str) or not value.strip():
        raise ConfigError(f"{field} должен быть непустой строкой")
    return value


def _as_str_tuple(value: object, field: str, *, allow_none: bool = False) -> tuple[str, ...] | None:
    if value is None and allow_none:
        return None
    if not isinstance(value, (list, tuple)) or not all(isinstance(item, str) for item in value):
        raise ConfigError(f"{field} должен быть списком строк")
    return tuple(value)
