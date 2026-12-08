package filter

import "testing"

const dockerOnly = `#вакансия
Ищем backend-разработчика.
Стек: Docker, Kubernetes, GitLab CI, Ansible, Terraform, Prometheus, Grafana, AWS.
`

func defaults(t *testing.T) *Filters {
	t.Helper()
	f, err := Compile([]string{"вакансия"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestHashtagBoundaries(t *testing.T) {
	f := defaults(t)
	cases := []struct {
		name string
		text string
		ok   bool
	}{
		{"exact", "#вакансия DevOps", true},
		{"upper", "#ВАКАНСИЯ SRE", true},
		{"mixed", "#Вакансия системный администратор", true},
		{"punctuation", "Ищем человека. #вакансия. DevOps", true},
		{"parentheses", "(#вакансия) platform engineer", true},
		{"emoji", "🔥#вакансия site reliability", true},
		{"inflection", "#вакансия системного администратора", true},
		{"sysadmin_ru", "ищем сисадмина #вакансия", true},
		{"linux_admin", "#вакансия администратор Linux", true},
		{"infra", "#вакансия специалист по инфраструктуре", true},
		{"dev_ops_spaced", "#вакансия dev ops", true},
		{"no_hash", "вакансия DevOps", false},
		{"plural", "#вакансии DevOps", false},
		{"underscore", "#вакансия_архив DevOps", false},
		{"glued_prefix", "super#вакансия DevOps", false},
		{"role_only", "DevOps engineer", false},
		{"hashtag_only", "#вакансия", false},
		{"developer_is_not_devops", "#вакансия senior developer", false},
		{"docker_stack", dockerOnly, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.MatchText(tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if got.OK() != tc.ok {
				t.Fatalf("ok=%v roles=%v tags=%v", got.OK(), got.Roles, got.Hashtags)
			}
		})
	}
}

func TestDockerDoesNotCancelARealRole(t *testing.T) {
	f := defaults(t)
	text := "#вакансия\nИщем DevOps-инженера. Docker и Kubernetes приветствуются."
	got, err := f.MatchText(text)
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK() {
		t.Fatal("expected match")
	}
	found := false
	for _, role := range got.Roles {
		if stringsContainsFold(role, "devops") {
			found = true
		}
	}
	if !found {
		t.Fatalf("roles %v", got.Roles)
	}
}

func TestNegationIsNotSemantic(t *testing.T) {
	f := defaults(t)
	got, err := f.MatchText("это не DevOps, это разработка #вакансия")
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK() {
		t.Fatal("lexical match expected")
	}
}

func TestExtraAndExcludeAndReplacement(t *testing.T) {
	base := defaults(t)
	bare := "#вакансия data engineer"
	got, err := base.MatchText(bare)
	if err != nil {
		t.Fatal(err)
	}
	if got.OK() {
		t.Fatal("data engineer is not a default role")
	}
	extra, err := Compile([]string{"вакансия"}, nil, []string{`\bdata\s+engineers?\b`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err = extra.MatchText(bare)
	if err != nil || !got.OK() {
		t.Fatalf("extra: %+v %v", got, err)
	}
	excluded, err := Compile([]string{"вакансия"}, nil, nil, []string{`стажиров\w*`})
	if err != nil {
		t.Fatal(err)
	}
	got, err = excluded.MatchText("#вакансия стажировка DevOps")
	if err != nil || got.OK() {
		t.Fatalf("exclude: %+v %v", got, err)
	}
	only := []string{`\bdata\s+engineers?\b`}
	replaced, err := Compile([]string{"вакансия"}, &only, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err = replaced.MatchText("#вакансия DevOps")
	if err != nil || got.OK() {
		t.Fatal("replaced list must drop DevOps")
	}
	got, err = replaced.MatchText(bare)
	if err != nil || !got.OK() {
		t.Fatal("replaced list must keep data engineer")
	}
}

func TestEmptyAndInvalid(t *testing.T) {
	f := defaults(t)
	got, err := f.MatchText("")
	if err != nil || got.OK() {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Compile([]string{"вакансия"}, &[]string{"("}, nil, nil); err == nil {
		t.Fatal("expected invalid pattern")
	}
	if _, err := Compile(nil, nil, nil, nil); err == nil {
		t.Fatal("expected hashtag error")
	}
}

func stringsContainsFold(s, sub string) bool {
	return len(s) >= len(sub) && (containsFold(s, sub))
}

func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if equalFoldASCII(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
