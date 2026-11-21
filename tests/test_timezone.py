import argparse
import sys
import unittest
from pathlib import Path
from unittest.mock import patch
from zoneinfo import ZoneInfoNotFoundError

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.config import require_timezone, resolve_settings
from vacancy_digest.errors import ConfigError


def _settings(**overrides):
    values = {"timezone": None}
    values.update(overrides)
    return resolve_settings(argparse.Namespace(**values), {})


class TimezoneTests(unittest.TestCase):
    def test_default_utc_and_moscow_resolve(self):
        self.assertEqual(_settings().timezone, "UTC")
        self.assertEqual(require_timezone("UTC"), "UTC")
        self.assertEqual(_settings(timezone="Europe/Moscow").timezone, "Europe/Moscow")

    def test_unknown_name_stays_a_validation_error(self):
        with self.assertRaises(ConfigError) as caught:
            require_timezone("Mars/Phobos")
        text = str(caught.exception)
        self.assertIn("Неизвестный часовой пояс: Mars/Phobos", text)
        self.assertIn("Europe/Moscow", text)
        self.assertNotIn("tzdata", text)
        self.assertNotIn("pip install", text)

    def test_missing_iana_database_tells_windows_to_install_tzdata(self):
        def missing(key):
            raise ZoneInfoNotFoundError(key)

        with patch("vacancy_digest.config.ZoneInfo", side_effect=missing):
            with self.assertRaises(ConfigError) as utc_error:
                require_timezone("UTC")
            with self.assertRaises(ConfigError) as moscow_error:
                require_timezone("Europe/Moscow")
        for caught in (utc_error, moscow_error):
            text = str(caught.exception)
            self.assertIn("tzdata", text)
            self.assertIn("pip install tzdata", text)
            self.assertIn("UTC", text)
            self.assertIn("Europe/Moscow", text)
            self.assertNotIn("Неизвестный часовой пояс", text)


if __name__ == "__main__":
    unittest.main()
