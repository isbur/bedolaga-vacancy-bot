import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.errors import ConfigError
from vacancy_digest.proxy import proxy_from_env, proxy_tuple_from_url
from vacancy_digest.telegram_io import build_client


class ProxyTests(unittest.TestCase):
    def test_default_is_no_proxy(self):
        self.assertIsNone(proxy_from_env({}))
        self.assertIsNone(proxy_from_env({"TELEGRAM_PROXY_URL": "  "}))

    def test_socks5_url_matches_the_working_tuple_and_uses_remote_dns(self):
        self.assertEqual(
            proxy_tuple_from_url("socks5://127.0.0.1:10818"),
            ("socks5", "127.0.0.1", 10818),
        )
        self.assertEqual(
            proxy_from_env({"TELEGRAM_PROXY_URL": " socks5h://127.0.0.1:10818 "}),
            ("socks5", "127.0.0.1", 10818),
        )

    def test_userinfo_keeps_remote_dns_and_errors_hide_the_secret(self):
        parsed = proxy_tuple_from_url("socks5://user:s%40cret@127.0.0.1:10818")
        self.assertEqual(parsed, ("socks5", "127.0.0.1", 10818, True, "user", "s@cret"))
        with self.assertRaises(ConfigError) as caught:
            proxy_tuple_from_url("socks5://user:s3cret@127.0.0.1")
        self.assertNotIn("s3cret", str(caught.exception))
        self.assertNotIn("user:", str(caught.exception))
        with self.assertRaises(ConfigError) as caught:
            proxy_tuple_from_url("http://user:s3cret@127.0.0.1:10818")
        self.assertNotIn("s3cret", str(caught.exception))

    def test_build_client_rejects_a_bad_proxy_before_telegram(self):
        with self.assertRaises(ConfigError) as caught:
            build_client_with_proxy("socks5://alice:s3cret@127.0.0.1")
        self.assertNotIn("s3cret", str(caught.exception))
        self.assertNotIn("alice", str(caught.exception))


def build_client_with_proxy(url: str):
    from unittest.mock import patch

    with patch.dict("os.environ", {"TELEGRAM_PROXY_URL": url}, clear=False):
        return build_client("anon", 1, "hash", 60)


if __name__ == "__main__":
    unittest.main()
