"""Hashtag plus role filter. Tool names alone are not a vacancy match."""

from __future__ import annotations

import re
from dataclasses import dataclass


# Role wording, not a list of tools. Docker/Kubernetes/CI are intentionally absent.
DEFAULT_ROLE_PATTERNS: tuple[str, ...] = (
    r"\bdev[\s\-]?ops\b",
    r"\bdevsecops\b",
    r"\bsre\b",
    r"\bsite\s+reliability\b",
    r"\breliability\s+engineers?\b",
    r"\bsys[\s\-]?admin\b",
    r"\bsystem[s]?\s+admin(?:istrator)?s?\b",
    r"\blinux\s+admin(?:istrator)?s?\b",
    r"\bunix\s+admin(?:istrator)?s?\b",
    r"\bplatform\s+engineers?\b",
    r"\bplatform\s+engineering\b",
    r"\binfrastructure\s+engineers?\b",
    r"\binfrastructure\s+engineering\b",
    r"(?<![\w])системн\w*\s+администратор\w*",
    r"(?<![\w])сисадмин\w*",
    r"(?<![\w])инфраструктур\w*",
    r"(?<![\w])linux[-\s]?админ\w*",
    r"(?<![\w])линукс[-\s]?админ\w*",
    r"(?<![\w])администратор\w*\s+(?:linux|линукс|unix|юникс|сервер\w*)",
    r"(?<![\w])инженер\w*\s+(?:по\s+)?инфраструктур\w*",
    r"(?<![\w])инженер\w*\s+(?:devops|sre)\b",
)


@dataclass(frozen=True)
class CompiledFilters:
    hashtags: re.Pattern[str]
    roles: tuple[re.Pattern[str], ...]
    exclude: tuple[re.Pattern[str], ...]


@dataclass(frozen=True)
class Match:
    hashtags: tuple[str, ...]
    roles: tuple[str, ...]

    @property
    def ok(self) -> bool:
        return bool(self.hashtags) and bool(self.roles)


def compile_filters(
    *,
    hashtags: tuple[str, ...] | list[str],
    role_patterns: tuple[str, ...] | list[str] | None,
    extra_role_patterns: tuple[str, ...] | list[str] = (),
    exclude_patterns: tuple[str, ...] | list[str] = (),
) -> CompiledFilters:
    tags = _clean_hashtags(hashtags)
    if not tags:
        raise ValueError("at least one hashtag is required")
    selected = DEFAULT_ROLE_PATTERNS if role_patterns is None else tuple(role_patterns)
    roles = tuple(selected) + tuple(extra_role_patterns)
    return CompiledFilters(
        hashtags=_compile_hashtags(tags),
        roles=tuple(_compile_user_pattern(item, "role") for item in roles),
        exclude=tuple(_compile_user_pattern(item, "exclude") for item in exclude_patterns),
    )


def match_text(text: str | None, filters: CompiledFilters) -> Match:
    if not text:
        return Match((), ())
    found_tags = tuple(dict.fromkeys(item.group(0) for item in filters.hashtags.finditer(text)))
    if not found_tags:
        return Match((), ())
    if any(pattern.search(text) for pattern in filters.exclude):
        return Match(found_tags, ())
    roles: list[str] = []
    for pattern in filters.roles:
        found = pattern.search(text)
        if found:
            roles.append(found.group(0)[:120])
    return Match(found_tags, tuple(roles))


def _clean_hashtags(hashtags: tuple[str, ...] | list[str]) -> tuple[str, ...]:
    cleaned: list[str] = []
    for tag in hashtags:
        if not isinstance(tag, str):
            raise ValueError("hashtag must be a string")
        normalized = tag.strip().lstrip("#").casefold()
        if not normalized or any(char.isspace() for char in normalized):
            raise ValueError("hashtag must be a single token")
        cleaned.append(normalized)
    # Longer tags first so a shorter alternative cannot win inside a longer one.
    unique = sorted(dict.fromkeys(cleaned), key=len, reverse=True)
    return tuple(unique)


def _compile_hashtags(tags: tuple[str, ...]) -> re.Pattern[str]:
    body = "|".join(re.escape(tag) for tag in tags)
    return re.compile(rf"(?<![\w])#(?:{body})(?![\w])", re.IGNORECASE)


def _compile_user_pattern(pattern: str, kind: str) -> re.Pattern[str]:
    if not isinstance(pattern, str) or not pattern.strip():
        raise ValueError(f"empty {kind} pattern")
    try:
        return re.compile(pattern, re.IGNORECASE)
    except re.error as exc:
        raise ValueError(f"invalid {kind} pattern: {exc}") from exc
