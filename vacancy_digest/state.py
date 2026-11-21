"""SQLite checkpoint. The scan cursor moves only after a digest is committed."""

from __future__ import annotations

import sqlite3
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path

from vacancy_digest.errors import StateError
from vacancy_digest.models import ensure_aware

SCHEMA = """
CREATE TABLE IF NOT EXISTS kv (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS digests (
    digest_id TEXT PRIMARY KEY,
    status TEXT NOT NULL CHECK (status IN ('pending', 'acked')),
    created_at TEXT NOT NULL,
    through_message_id INTEGER NOT NULL,
    examined_count INTEGER NOT NULL,
    item_count INTEGER NOT NULL,
    payload BLOB NOT NULL,
    acked_at TEXT
);

CREATE TABLE IF NOT EXISTS processed_messages (
    message_id INTEGER PRIMARY KEY,
    digest_id TEXT NOT NULL REFERENCES digests(digest_id),
    matched INTEGER NOT NULL,
    processed_at TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS digests_one_pending
    ON digests(status) WHERE status = 'pending';
"""


@dataclass(frozen=True)
class Bounds:
    min_id: int
    not_before: datetime
    first_run: bool


@dataclass(frozen=True)
class PreparedDigest:
    digest_id: str
    payload: bytes
    through_message_id: int
    examined_count: int
    item_count: int
    created_at: datetime
    matched_ids: tuple[int, ...]
    processed_ids: tuple[int, ...]
    not_before_next: datetime


class StateStore:
    def __init__(self, path: Path | str) -> None:
        self.path = Path(path)
        if self.path.parent and not self.path.parent.exists():
            self.path.parent.mkdir(parents=True, exist_ok=True)
        self.conn = sqlite3.connect(self.path, timeout=30, isolation_level=None)
        self.conn.row_factory = sqlite3.Row
        self.conn.execute("PRAGMA foreign_keys = ON")
        self.conn.execute("PRAGMA busy_timeout = 5000")
        self._init_schema()

    def close(self) -> None:
        self.conn.close()

    def __enter__(self) -> StateStore:
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.close()

    @property
    def bootstrapped(self) -> bool:
        return self._get("bootstrapped") == "1"

    @property
    def last_prepared_message_id(self) -> int:
        raw = self._get("last_prepared_message_id")
        return int(raw) if raw is not None else 0

    @property
    def not_before_raw(self) -> str | None:
        return self._get("not_before")

    @property
    def chat_id(self) -> int | None:
        raw = self._get("chat_id")
        return int(raw) if raw is not None else None

    def bounds(self, now: datetime, lookback_hours: int) -> Bounds:
        now = ensure_aware(now)
        if not self.bootstrapped:
            return Bounds(
                min_id=0,
                not_before=now - timedelta(hours=lookback_hours),
                first_run=True,
            )
        raw_floor = self.not_before_raw
        if raw_floor is None:
            floor = now - timedelta(hours=lookback_hours)
        else:
            floor = ensure_aware(datetime.fromisoformat(raw_floor))
        return Bounds(
            min_id=self.last_prepared_message_id,
            not_before=floor,
            first_run=False,
        )

    def ensure_chat(self, chat_id: int) -> None:
        current = self.chat_id
        if current is not None and current != chat_id:
            raise StateError(
                f"База состояния привязана к чату {current}, запрошен {chat_id}. "
                "Укажите другой файл --state."
            )

    def get_pending(self) -> tuple[str, bytes] | None:
        row = self.conn.execute(
            "SELECT digest_id, payload FROM digests WHERE status = 'pending'"
        ).fetchone()
        if row is None:
            return None
        payload = row["payload"]
        if isinstance(payload, str):
            payload = payload.encode("utf-8")
        return str(row["digest_id"]), bytes(payload)

    def processed_ids(self, ids: list[int] | tuple[int, ...]) -> set[int]:
        if not ids:
            return set()
        found: set[int] = set()
        pending = list(ids)
        while pending:
            chunk = pending[:500]
            pending = pending[500:]
            placeholders = ",".join("?" for _ in chunk)
            rows = self.conn.execute(
                f"SELECT message_id FROM processed_messages WHERE message_id IN ({placeholders})",
                chunk,
            ).fetchall()
            found.update(int(row["message_id"]) for row in rows)
        return found

    def list_processed(self) -> list[tuple[int, int]]:
        rows = self.conn.execute(
            "SELECT message_id, matched FROM processed_messages ORDER BY message_id"
        ).fetchall()
        return [(int(row["message_id"]), int(row["matched"])) for row in rows]

    def commit_prepared(self, prepared: PreparedDigest, *, chat_id: int) -> None:
        self._begin()
        try:
            self.ensure_chat(chat_id)
            if self.get_pending() is not None:
                raise StateError("Уже есть неподтверждённый дайджест. Сначала ack или повторная выдача.")
            status = "pending" if prepared.item_count else "acked"
            acked_at = prepared.created_at.isoformat() if status == "acked" else None
            self.conn.execute(
                """
                INSERT INTO digests (
                    digest_id, status, created_at, through_message_id,
                    examined_count, item_count, payload, acked_at
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    prepared.digest_id,
                    status,
                    prepared.created_at.isoformat(),
                    prepared.through_message_id,
                    prepared.examined_count,
                    prepared.item_count,
                    prepared.payload,
                    acked_at,
                ),
            )
            matched = set(prepared.matched_ids)
            for message_id in prepared.processed_ids:
                self.conn.execute(
                    """
                    INSERT OR IGNORE INTO processed_messages
                        (message_id, digest_id, matched, processed_at)
                    VALUES (?, ?, ?, ?)
                    """,
                    (
                        message_id,
                        prepared.digest_id,
                        1 if message_id in matched else 0,
                        prepared.created_at.isoformat(),
                    ),
                )
            self._set("bootstrapped", "1")
            self._set("last_prepared_message_id", str(prepared.through_message_id))
            self._set("not_before", prepared.not_before_next.isoformat())
            self._set("chat_id", str(chat_id))
            self.conn.execute("COMMIT")
        except Exception:
            self._rollback()
            raise

    def ack(self, digest_id: str | None, now: datetime) -> dict[str, object]:
        now = ensure_aware(now)
        self._begin()
        try:
            row = self.conn.execute(
                "SELECT digest_id FROM digests WHERE status = 'pending'"
            ).fetchone()
            if row is None:
                self.conn.execute("COMMIT")
                return {"acked": False, "reason": "no_pending", "digest_id": None}
            current = str(row["digest_id"])
            if digest_id is not None and digest_id != current:
                self.conn.execute("COMMIT")
                return {
                    "acked": False,
                    "reason": "digest_id_mismatch",
                    "digest_id": current,
                }
            self.conn.execute(
                "UPDATE digests SET status = 'acked', acked_at = ? WHERE digest_id = ?",
                (now.isoformat(), current),
            )
            self.conn.execute("COMMIT")
            return {"acked": True, "reason": None, "digest_id": current}
        except Exception:
            self._rollback()
            raise

    def status(self) -> dict[str, object]:
        pending = self.get_pending()
        item_count = None
        if pending is not None:
            import json

            item_count = json.loads(pending[1].decode("utf-8")).get("item_count")
        count = self.conn.execute("SELECT COUNT(*) AS n FROM processed_messages").fetchone()
        return {
            "bootstrapped": self.bootstrapped,
            "chat_id": self.chat_id,
            "last_prepared_message_id": self.last_prepared_message_id,
            "not_before": self.not_before_raw,
            "pending_digest_id": None if pending is None else pending[0],
            "pending_item_count": item_count,
            "processed_count": int(count["n"]),
            "state_path": str(self.path),
        }

    def _init_schema(self) -> None:
        try:
            self.conn.executescript(SCHEMA)
        except sqlite3.Error as exc:
            raise StateError("Не удалось открыть базу состояния") from exc

    def _get(self, key: str) -> str | None:
        row = self.conn.execute("SELECT value FROM kv WHERE key = ?", (key,)).fetchone()
        if row is None:
            return None
        return str(row["value"])

    def _set(self, key: str, value: str) -> None:
        self.conn.execute(
            "INSERT INTO kv (key, value) VALUES (?, ?) "
            "ON CONFLICT(key) DO UPDATE SET value = excluded.value",
            (key, value),
        )

    def _begin(self) -> None:
        try:
            self.conn.execute("BEGIN IMMEDIATE")
        except sqlite3.OperationalError as exc:
            raise StateError("База состояния занята или недоступна") from exc

    def _rollback(self) -> None:
        try:
            self.conn.execute("ROLLBACK")
        except sqlite3.Error:
            pass
