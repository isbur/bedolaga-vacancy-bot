"""One process at a time for a session file. The session itself is never deleted."""

from __future__ import annotations

import os
from pathlib import Path

from vacancy_digest.errors import StateError


def session_filename(session: str) -> Path:
    path = Path(session)
    if not str(path).endswith(".session"):
        path = Path(str(path) + ".session")
    return path


class SessionLock:
    def __init__(self, session: str) -> None:
        self.path = session_filename(session)
        self.lock_path = Path(str(self.path) + ".lock")
        self._handle = None

    def __enter__(self) -> SessionLock:
        if self.lock_path.parent and not self.lock_path.parent.exists():
            self.lock_path.parent.mkdir(parents=True, exist_ok=True)
        handle = open(self.lock_path, "a+b")
        try:
            if handle.seek(0, os.SEEK_END) == 0:
                handle.write(b"\0")
                handle.flush()
            handle.seek(0)
            _lock(handle)
        except OSError as exc:
            handle.close()
            raise StateError(
                f"Сессия {self.path.name} уже открыта другим процессом. "
                "Закройте окно, где идёт вход, и повторите команду. Файл сессии не удалён."
            ) from exc
        self._handle = handle
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        handle = self._handle
        self._handle = None
        if handle is None:
            return
        try:
            handle.seek(0)
            _unlock(handle)
        finally:
            handle.close()


def _lock(handle) -> None:
    if os.name == "nt":
        import msvcrt

        msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
        return
    import fcntl

    fcntl.flock(handle.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)


def _unlock(handle) -> None:
    if os.name == "nt":
        import msvcrt

        msvcrt.locking(handle.fileno(), msvcrt.LK_UNLCK, 1)
        return
    import fcntl

    fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
