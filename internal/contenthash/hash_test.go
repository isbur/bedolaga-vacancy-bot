package contenthash

import "testing"

func TestNormalizeRepostNoise(t *testing.T) {
	base := "#вакансия\nИщем DevOps-инженера. https://example.com/job"
	repost := "🔥 #ВАКАНСИЯ   ищем   devops инженера!!! t.me/secret_contact @other_hr"
	if got, want := Normalize(repost), Normalize(base); got != want {
		t.Fatalf("Normalize() = %q, want %q", got, want)
	}
	if Hash(base) != Hash(repost) {
		t.Fatal("near-repost hashes differ")
	}
}

func TestNormalizeZeroWidthAndCase(t *testing.T) {
	plain := "DevOps"
	glued := "Dev\u200bOps"
	if Normalize(plain) != Normalize(glued) {
		t.Fatalf("%q vs %q", Normalize(plain), Normalize(glued))
	}
	if Normalize("  SRE\tengineer ") != "sre engineer" {
		t.Fatalf("got %q", Normalize("  SRE\tengineer "))
	}
}

func TestNormalizeKeepsDifferentVacanciesApart(t *testing.T) {
	a := "#вакансия DevOps в банк"
	b := "#вакансия системный администратор в банк"
	if Hash(a) == Hash(b) {
		t.Fatal("different vacancies collapsed")
	}
}

func TestNormalizeEmpty(t *testing.T) {
	if !Empty("   !!! 🔥 https://t.me/x @user ") {
		t.Fatal("expected empty fingerprint")
	}
	if Empty("#вакансия DevOps") {
		t.Fatal("expected content")
	}
	if Hash("") != Hash("   ") {
		t.Fatal("blank inputs should hash the same")
	}
}
