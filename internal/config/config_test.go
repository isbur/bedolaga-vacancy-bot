package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleFile(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config.gotd.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatID != -1002941121338 || cfg.TopicTopMsgID != 513068 || cfg.SearchQuery != "#вакансия" {
		t.Fatalf("%+v", cfg)
	}
	if !cfg.UseDefaultRoles {
		t.Fatal("null role_patterns should keep defaults")
	}
	if cfg.Schedule.Hour != 9 || cfg.Timezone != "Europe/Moscow" || cfg.HTTPAddr != "127.0.0.1:8787" {
		t.Fatalf("schedule/http %+v %s %s", cfg.Schedule, cfg.Timezone, cfg.HTTPAddr)
	}
	if cfg.Proxy.Enabled || cfg.Proxy.Port != 1080 {
		t.Fatalf("proxy %+v", cfg.Proxy)
	}
	if !strings.HasSuffix(cfg.DBPath, "bedolaga.sqlite") || !filepath.IsAbs(cfg.DBPath) {
		t.Fatalf("db %s", cfg.DBPath)
	}
	if err := cfg.RequireAPI(); err == nil {
		t.Fatal("placeholder credentials must be rejected")
	}
	if _, err := cfg.Filters(); err != nil {
		t.Fatal(err)
	}
}

func TestPositiveChatIDAndReplacedRoles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{
	  "api_id": 1,
	  "api_hash": "abc",
	  "chat_id": 2941121338,
	  "role_patterns": ["data engineer"],
	  "timezone": "UTC",
	  "schedule": {"hour": 0, "minute": 5}
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatID != -1002941121338 {
		t.Fatalf("chat %d", cfg.ChatID)
	}
	if cfg.UseDefaultRoles || len(cfg.RolePatterns) != 1 {
		t.Fatalf("roles %+v default=%v", cfg.RolePatterns, cfg.UseDefaultRoles)
	}
	if err := cfg.RequireAPI(); err != nil {
		t.Fatal(err)
	}
	filters, err := cfg.Filters()
	if err != nil {
		t.Fatal(err)
	}
	ok, err := filters.MatchText("#вакансия DevOps")
	if err != nil {
		t.Fatal(err)
	}
	if ok.OK() {
		t.Fatal("replaced patterns must not keep DevOps")
	}
}

func TestUnknownFieldAndBadProxy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"nope": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("unknown field")
	}
	bad := `{
	  "proxy": {"enabled": true, "host": "", "port": 0}
	}`
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("bad proxy")
	}
}
