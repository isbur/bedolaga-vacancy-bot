import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from vacancy_digest.filters import compile_filters, match_text
from support import default_filters


DOCKER_ONLY = """#вакансия
Ищем backend-разработчика.
Стек: Docker, Kubernetes, GitLab CI, Ansible, Terraform, Prometheus, Grafana, AWS.
"""


class FilterTests(unittest.TestCase):
    def setUp(self):
        self.filters = default_filters()

    def test_hashtag_boundaries_are_case_insensitive(self):
        cases = {
            "exact": ("#вакансия DevOps", True),
            "upper": ("#ВАКАНСИЯ SRE", True),
            "mixed": ("#Вакансия системный администратор", True),
            "punctuation": ("Ищем человека. #вакансия. DevOps", True),
            "parentheses": ("(#вакансия) platform engineer", True),
            "emoji": ("🔥#вакансия site reliability", True),
            "inflection": ("#вакансия системного администратора", True),
            "sysadmin_ru": ("ищем сисадмина #вакансия", True),
            "linux_admin": ("#вакансия администратор Linux", True),
            "infra": ("#вакансия специалист по инфраструктуре", True),
            "dev_ops_spaced": ("#вакансия dev ops", True),
            "no_hash": ("вакансия DevOps", False),
            "plural": ("#вакансии DevOps", False),
            "underscore": ("#вакансия_архив DevOps", False),
            "glued_prefix": ("super#вакансия DevOps", False),
            "role_only": ("DevOps engineer", False),
            "hashtag_only": ("#вакансия", False),
            "developer_is_not_devops": ("#вакансия senior developer", False),
            "docker_stack": (DOCKER_ONLY, False),
        }
        for name, (text, expected) in cases.items():
            with self.subTest(name=name):
                self.assertEqual(match_text(text, self.filters).ok, expected)

    def test_docker_does_not_cancel_a_real_role(self):
        text = "#вакансия\nИщем DevOps-инженера. Docker и Kubernetes приветствуются."
        found = match_text(text, self.filters)
        self.assertTrue(found.ok)
        self.assertTrue(any("devops" in role.casefold() for role in found.roles))

    def test_negation_is_not_semantic(self):
        # The filter is lexical. It does not understand «не DevOps».
        found = match_text("это не DevOps, это разработка #вакансия", self.filters)
        self.assertTrue(found.ok)

    def test_extra_role_pattern_is_configurable(self):
        bare = "#вакансия data engineer"
        self.assertFalse(match_text(bare, self.filters).ok)
        custom = compile_filters(
            hashtags=("вакансия",),
            role_patterns=None,
            extra_role_patterns=(r"\bdata\s+engineers?\b",),
            exclude_patterns=(),
        )
        self.assertTrue(match_text(bare, custom).ok)

    def test_exclude_pattern_rejects_a_matching_post(self):
        custom = compile_filters(
            hashtags=("вакансия",),
            role_patterns=None,
            extra_role_patterns=(),
            exclude_patterns=(r"стажиров\w*",),
        )
        text = "#вакансия стажировка DevOps"
        self.assertFalse(match_text(text, custom).ok)

    def test_replaced_role_list_does_not_keep_defaults(self):
        custom = compile_filters(
            hashtags=("вакансия",),
            role_patterns=(r"\bdata\s+engineers?\b",),
            extra_role_patterns=(),
            exclude_patterns=(),
        )
        self.assertFalse(match_text("#вакансия DevOps", custom).ok)
        self.assertTrue(match_text("#вакансия data engineer", custom).ok)

    def test_empty_text_does_not_match(self):
        self.assertFalse(match_text("", self.filters).ok)
        self.assertFalse(match_text(None, self.filters).ok)

    def test_invalid_role_pattern_is_rejected(self):
        with self.assertRaises(ValueError):
            compile_filters(
                hashtags=("вакансия",),
                role_patterns=("(",),
                extra_role_patterns=(),
                exclude_patterns=(),
            )


if __name__ == "__main__":
    unittest.main()
