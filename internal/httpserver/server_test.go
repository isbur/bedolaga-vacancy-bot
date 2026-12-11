package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/app"
	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
	"github.com/isbur/bedolaga-vacancy-bot/internal/monitor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

func TestListReadStatusAndSearch(t *testing.T) {
	svc := testService(t, func(context.Context) (monitor.Result, error) {
		return monitor.Result{Examined: 3, Found: 1, Added: 1}, nil
	})
	ctx := context.Background()
	_, err := svc.Store.InsertVacancy(ctx, store.Incoming{
		MessageID: 10, ChatID: svc.Cfg.ChatID, Text: "#вакансия DevOps инженер",
		Link: "https://t.me/c/2941121338/10", MessageUnix: 1_700_000_000,
		MatchedRoles: []string{"DevOps"}, Now: time.Unix(1_700_000_100, 0), AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := svc.Store.InsertVacancy(ctx, store.Incoming{
		MessageID: 12, ChatID: svc.Cfg.ChatID, Text: "#вакансия дизайнер интерфейсов",
		Link: "https://t.me/c/2941121338/12", MessageUnix: 1_700_000_300,
		MatchedRoles: nil, Now: time.Unix(1_700_000_300, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Store.InsertVacancy(ctx, store.Incoming{
		MessageID: 11, ChatID: svc.Cfg.ChatID, Text: "#вакансия DevOps инженер",
		Link: "https://t.me/c/2941121338/11", MessageUnix: 1_700_000_200,
		MatchedRoles: []string{"DevOps"}, Now: time.Unix(1_700_000_200, 0), AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(svc, os.DirFS(".")))
	t.Cleanup(ts.Close)

	var feed struct {
		Vacancies []app.VacancyJSON `json:"vacancies"`
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 1 || feed.Vacancies[0].MessageID != 10 || !feed.Vacancies[0].Selected {
		t.Fatalf("selected %+v", feed.Vacancies)
	}
	if !strings.Contains(feed.Vacancies[0].Link, "/10") {
		t.Fatal(feed.Vacancies[0].Link)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=all", &feed)
	if len(feed.Vacancies) != 3 {
		t.Fatalf("all saved %d", len(feed.Vacancies))
	}

	res, err := http.Post(ts.URL+"/api/vacancies/"+strconv.FormatInt(plain.Vacancy.ID, 10)+"/select", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("select %d", res.StatusCode)
	}
	var picked app.VacancyJSON
	if err := json.NewDecoder(res.Body).Decode(&picked); err != nil {
		t.Fatal(err)
	}
	if !picked.Selected || picked.SelectionSource != store.SelectionManual {
		t.Fatalf("picked %+v", picked)
	}
	resAgain, err := http.Post(ts.URL+"/api/vacancies/"+strconv.FormatInt(plain.Vacancy.ID, 10)+"/select", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resAgain.Body.Close()
	if resAgain.StatusCode != http.StatusOK {
		t.Fatalf("select again %d", resAgain.StatusCode)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 2 {
		t.Fatalf("selected after manual %+v", feed.Vacancies)
	}

	res, err = http.Post(ts.URL+"/api/vacancies/1/read", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("read %d", res.StatusCode)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 2 {
		t.Fatalf("read must not drop a selected post %+v", feed.Vacancies)
	}

	var status app.StatusJSON
	getJSON(t, ts.URL+"/api/status", &status)
	if status.Counts.Read != 1 || status.Counts.Archived != 1 || status.Counts.Selected != 2 || status.Counts.Total != 3 {
		t.Fatalf("counts %+v", status.Counts)
	}
	if status.Schedule.Hour != 23 || status.Schedule.Timezone != "UTC" {
		t.Fatalf("schedule %+v", status.Schedule)
	}

	res, err = http.Post(ts.URL+"/api/search", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search %d", res.StatusCode)
	}
	getJSON(t, ts.URL+"/api/status", &status)
	if status.LastRun == nil || status.LastRun.Status != "ok" || status.LastRun.Added != 1 {
		t.Fatalf("last run %+v", status.LastRun)
	}
}

func TestUnselectKeepsPostAndBlocksAutoSelect(t *testing.T) {
	svc := testService(t, func(context.Context) (monitor.Result, error) {
		return monitor.Result{}, nil
	})
	ctx := context.Background()
	auto, err := svc.Store.InsertVacancy(ctx, store.Incoming{
		MessageID: 30, ChatID: svc.Cfg.ChatID, Text: "#вакансия DevOps инженер",
		Link: "https://t.me/c/2941121338/30", MessageUnix: 300,
		MatchedRoles: []string{"DevOps"}, Now: time.Unix(300, 0), AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := svc.Store.InsertVacancy(ctx, store.Incoming{
		MessageID: 20, ChatID: svc.Cfg.ChatID, Text: "#вакансия дизайнер",
		Link: "https://t.me/c/2941121338/20", MessageUnix: 200,
		MatchedRoles: nil, Now: time.Unix(200, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(svc, os.DirFS(".")))
	t.Cleanup(ts.Close)

	res, err := http.Post(ts.URL+"/api/vacancies/"+strconv.FormatInt(plain.Vacancy.ID, 10)+"/select", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("select %d", res.StatusCode)
	}

	removed := postVacancy(t, ts.URL+"/api/vacancies/"+strconv.FormatInt(auto.Vacancy.ID, 10)+"/unselect")
	if removed.Selected || removed.ID != auto.Vacancy.ID || removed.Text != auto.Vacancy.Text || removed.Status != store.StatusNew {
		t.Fatalf("unselect auto %+v", removed)
	}
	removed = postVacancy(t, ts.URL+"/api/vacancies/"+strconv.FormatInt(plain.Vacancy.ID, 10)+"/unselect")
	if removed.Selected || removed.SelectionSource != "" {
		t.Fatalf("unselect manual %+v", removed)
	}
	again := postVacancy(t, ts.URL+"/api/vacancies/"+strconv.FormatInt(plain.Vacancy.ID, 10)+"/unselect")
	if again.Selected {
		t.Fatalf("repeat %+v", again)
	}

	var feed struct {
		Vacancies []app.VacancyJSON `json:"vacancies"`
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 0 {
		t.Fatalf("selected %+v", feed.Vacancies)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=all", &feed)
	if len(feed.Vacancies) != 2 {
		t.Fatalf("all %d", len(feed.Vacancies))
	}
	var one app.VacancyJSON
	getJSON(t, ts.URL+"/api/vacancies/"+strconv.FormatInt(auto.Vacancy.ID, 10), &one)
	if one.Text == "" || one.Selected {
		t.Fatalf("detail %+v", one)
	}

	missing, err := http.Post(ts.URL+"/api/vacancies/999/unselect", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer missing.Body.Close()
	if missing.StatusCode != http.StatusNotFound {
		t.Fatalf("missing %d", missing.StatusCode)
	}

	for _, id := range []int64{30, 20} {
		if _, err := svc.Store.InsertVacancy(ctx, store.Incoming{
			MessageID: id, ChatID: svc.Cfg.ChatID, Text: "повтор",
			Link: "https://t.me/c/2941121338/" + strconv.FormatInt(id, 10), MessageUnix: 400,
			MatchedRoles: []string{"DevOps"}, Now: time.Unix(400, 0), AutoSelect: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 0 {
		t.Fatalf("auto-filter restored %+v", feed.Vacancies)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=all", &feed)
	if len(feed.Vacancies) != 2 {
		t.Fatalf("all after ingest %d", len(feed.Vacancies))
	}

	back := postVacancy(t, ts.URL+"/api/vacancies/"+strconv.FormatInt(auto.Vacancy.ID, 10)+"/select")
	if !back.Selected || back.SelectionSource != store.SelectionManual {
		t.Fatalf("add back %+v", back)
	}
	getJSON(t, ts.URL+"/api/vacancies?view=selected", &feed)
	if len(feed.Vacancies) != 1 || feed.Vacancies[0].ID != auto.Vacancy.ID {
		t.Fatalf("selected after add back %+v", feed.Vacancies)
	}

	var status app.StatusJSON
	getJSON(t, ts.URL+"/api/status", &status)
	if status.Counts.Selected != 1 || status.Counts.Total != 2 {
		t.Fatalf("counts %+v", status.Counts)
	}
}

func postVacancy(t *testing.T, url string) app.VacancyJSON {
	t.Helper()
	res, err := http.Post(url, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %d", url, res.StatusCode)
	}
	var row app.VacancyJSON
	if err := json.NewDecoder(res.Body).Decode(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestSearchBusy(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	svc := testService(t, func(context.Context) (monitor.Result, error) {
		once.Do(func() { close(started) })
		<-release
		return monitor.Result{}, nil
	})
	ts := httptest.NewServer(New(svc, os.DirFS(".")))
	t.Cleanup(ts.Close)

	firstDone := make(chan int, 1)
	go func() {
		res, err := http.Post(ts.URL+"/api/search", "application/json", nil)
		if err != nil {
			firstDone <- 0
			return
		}
		defer res.Body.Close()
		firstDone <- res.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("search did not start")
	}
	res, err := http.Post(ts.URL+"/api/search", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("busy %d", res.StatusCode)
	}
	close(release)
	if code := <-firstDone; code != http.StatusOK {
		t.Fatalf("first %d", code)
	}
}

func testService(t *testing.T, run func(context.Context) (monitor.Result, error)) *app.Service {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{
	  "api_id": 1,
	  "api_hash": "test-hash",
	  "session_path": "session.json",
	  "chat_id": -1002941121338,
	  "topic_top_msg_id": 513068,
	  "timezone": "UTC",
	  "schedule": {"hour": 23, "minute": 59},
	  "http_addr": "127.0.0.1:9",
	  "db_path": "t.sqlite"
	}`
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &app.Service{Cfg: cfg, Store: st, Run: run}
}

func getJSON(t *testing.T, url string, dest any) {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %d", url, res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(dest); err != nil {
		t.Fatal(err)
	}
}

func writeFile(path, body string) error {
	return osWrite(path, body)
}
