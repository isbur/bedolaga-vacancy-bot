package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/contenthash"
	"github.com/isbur/bedolaga-vacancy-bot/internal/cursor"
)

func TestInsertHardAndSoftDedup(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	text := "#вакансия Ищем DevOps-инженера https://example.com/a"
	repost := "🔥 #ВАКАНСИЯ   ищем devops инженера @hr_one"

	if contenthash.Hash(text) != contenthash.Hash(repost) {
		t.Fatal("fixture is not a near-repost")
	}

	first, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 100, ChatID: -1002941121338, Text: text, Link: "https://t.me/c/2941121338/100",
		MessageUnix: 1_700_000_000, MatchedRoles: []string{"DevOps"}, Now: now, AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.SoftDuplicate || first.HardDuplicate || first.Vacancy.Status != StatusNew || !first.Vacancy.Selected || first.Vacancy.SelectionSource != SelectionAuto {
		t.Fatalf("first %+v", first)
	}

	later := now.Add(time.Hour)
	again, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 100, ChatID: -1002941121338, Text: "ignored edit", Link: "https://t.me/c/2941121338/100",
		MessageUnix: 1_700_000_000, MatchedRoles: []string{"DevOps"}, Now: later,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.Created || !again.HardDuplicate || again.Vacancy.ID != first.Vacancy.ID {
		t.Fatalf("hard %+v", again)
	}
	if again.Vacancy.Text != text {
		t.Fatalf("hard dedup rewrote text: %q", again.Vacancy.Text)
	}
	if again.Vacancy.LastSeenUnix != later.Unix() {
		t.Fatalf("last_seen = %d", again.Vacancy.LastSeenUnix)
	}

	soft, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 250, ChatID: -1002941121338, Text: repost, Link: "https://t.me/c/2941121338/250",
		MessageUnix: 1_700_000_100, MatchedRoles: []string{"DevOps"}, Now: later, AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !soft.Created || !soft.SoftDuplicate || soft.HardDuplicate {
		t.Fatalf("soft flags %+v", soft)
	}
	if soft.Vacancy.DuplicateOf == nil || *soft.Vacancy.DuplicateOf != first.Vacancy.ID {
		t.Fatalf("duplicate_of %+v", soft.Vacancy.DuplicateOf)
	}
	if soft.Vacancy.Status != StatusArchived || soft.Vacancy.Selected {
		t.Fatalf("status %s selected %v", soft.Vacancy.Status, soft.Vacancy.Selected)
	}

	other, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 300, ChatID: -1002941121338, Text: "#вакансия системный администратор банка",
		Link: "https://t.me/c/2941121338/300", MessageUnix: 1_700_000_200,
		MatchedRoles: []string{"системный администратор"}, Now: later, AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !other.Created || other.SoftDuplicate || other.Vacancy.Status != StatusNew || other.Vacancy.DuplicateOf != nil {
		t.Fatalf("other %+v", other)
	}

	listed, err := st.List(ctx, ViewSelected, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 {
		t.Fatalf("new feed len %d", len(listed))
	}
	if listed[0].MessageID != 300 || listed[1].MessageID != 100 {
		t.Fatalf("order %+v %+v", listed[0].MessageID, listed[1].MessageID)
	}
	all, err := st.List(ctx, ViewAll, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("all len %d", len(all))
	}

	read, err := st.MarkRead(ctx, first.Vacancy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read.Status != StatusRead {
		t.Fatalf("read status %s", read.Status)
	}
	archived, err := st.MarkRead(ctx, soft.Vacancy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Status != StatusArchived {
		t.Fatalf("archived became %s", archived.Status)
	}
	counts, err := st.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.New != 1 || counts.Read != 1 || counts.Archived != 1 || counts.Total != 3 {
		t.Fatalf("counts %+v", counts)
	}
	if _, err := st.Get(ctx, 999); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	want := cursor.State{MessageID: 40, MessageUnix: 77, BackfillBefore: 12, SeenHighID: 90, SeenHighUnix: 80, MinUnix: 10}
	if err := st.SaveCursor(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadCursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %+v", got)
	}
}

func TestRuns(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	id, err := st.StartRun(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	// A crash leaves the row running; the next start closes it.
	id2, err := st.StartRun(ctx, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.runByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "fail" || first.Error != "прервано" {
		t.Fatalf("stale %+v", first)
	}
	finished, err := st.FinishRun(ctx, id2, now.Add(2*time.Minute), "ok", 4, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != "ok" || finished.Found != 4 || finished.Added != 1 || finished.FinishedUnix == nil {
		t.Fatalf("%+v", finished)
	}
	last, ok, err := st.LastRun(ctx)
	if err != nil || !ok || last.ID != id2 {
		t.Fatalf("last %+v %v %v", last, ok, err)
	}
}

func TestManualSelectSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v.sqlite")
	ctx := context.Background()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 7, ChatID: -1002941121338, Text: "#вакансия дизайнер",
		Link: "https://t.me/c/2941121338/7", MessageUnix: 50,
		MatchedRoles: []string{}, Now: time.Unix(50, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Vacancy.Selected {
		t.Fatal("unmatched post must not be auto-selected")
	}
	picked, err := st.Select(ctx, saved.Vacancy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !picked.Selected || picked.SelectionSource != SelectionManual {
		t.Fatalf("%+v", picked)
	}
	again, err := st.Select(ctx, saved.Vacancy.ID)
	if err != nil || again.SelectionSource != SelectionManual {
		t.Fatalf("repeat %+v %v", again, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	row, err := reopened.Get(ctx, saved.Vacancy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.Selected || row.SelectionSource != SelectionManual {
		t.Fatalf("reopened %+v", row)
	}
	selected, err := reopened.List(ctx, ViewSelected, 10, 0)
	if err != nil || len(selected) != 1 || selected[0].ID != row.ID {
		t.Fatalf("selected %+v %v", selected, err)
	}
}

func TestMigrateMarksOldRoleMatchesSelected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "old.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE vacancies (
  id INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL UNIQUE,
  chat_id INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  text TEXT NOT NULL,
  link TEXT NOT NULL,
  message_unix INTEGER NOT NULL,
  matched_roles TEXT NOT NULL,
  status TEXT NOT NULL,
  first_seen_unix INTEGER NOT NULL,
  last_seen_unix INTEGER NOT NULL,
  duplicate_of INTEGER
);
INSERT INTO vacancies (
  message_id, chat_id, content_hash, text, link, message_unix, matched_roles,
  status, first_seen_unix, last_seen_unix
) VALUES
  (1, -100, 'a', '#вакансия DevOps', 'https://t.me/c/1/1', 10, '["DevOps"]', 'new', 10, 10),
  (2, -100, 'a', '#вакансия DevOps', 'https://t.me/c/1/2', 11, '["DevOps"]', 'archived', 11, 11);
PRAGMA user_version = 1;
`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	selected, err := st.List(context.Background(), ViewSelected, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].MessageID != 1 || selected[0].SelectionSource != SelectionAuto || selected[0].Dismissed {
		t.Fatalf("%+v", selected)
	}
	all, err := st.List(context.Background(), ViewAll, 10, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("all %+v %v", all, err)
	}
}

func TestUnselectSurvivesRestartAndIngest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v.sqlite")
	ctx := context.Background()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	auto, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 30, ChatID: -1002941121338, Text: "#вакансия DevOps инженер",
		Link: "https://t.me/c/2941121338/30", MessageUnix: 300,
		MatchedRoles: []string{"DevOps"}, Now: now, AutoSelect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	manual, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 20, ChatID: -1002941121338, Text: "#вакансия дизайнер",
		Link: "https://t.me/c/2941121338/20", MessageUnix: 200,
		MatchedRoles: nil, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	picked, err := st.Select(ctx, manual.Vacancy.ID)
	if err != nil || !picked.Selected || picked.SelectionSource != SelectionManual || picked.Dismissed {
		t.Fatalf("manual %+v %v", picked, err)
	}
	read, err := st.MarkRead(ctx, auto.Vacancy.ID)
	if err != nil || read.Status != StatusRead {
		t.Fatalf("read %+v %v", read, err)
	}

	for _, id := range []int64{auto.Vacancy.ID, manual.Vacancy.ID} {
		row, err := st.Unselect(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Selected || !row.Dismissed || row.SelectionSource != "" {
			t.Fatalf("unselect %+v", row)
		}
		again, err := st.Unselect(ctx, id)
		if err != nil || again.Selected || !again.Dismissed {
			t.Fatalf("repeat unselect %+v %v", again, err)
		}
	}
	if _, err := st.Unselect(ctx, 999); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
	kept, err := st.Get(ctx, auto.Vacancy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if kept.Status != StatusRead || kept.Text != "#вакансия DevOps инженер" || kept.MessageID != 30 {
		t.Fatalf("row changed %+v", kept)
	}
	selected, err := st.List(ctx, ViewSelected, 10, 0)
	if err != nil || len(selected) != 0 {
		t.Fatalf("selected %+v %v", selected, err)
	}
	all, err := st.List(ctx, ViewAll, 10, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("all %+v %v", all, err)
	}
	counts, err := st.Counts(ctx)
	if err != nil || counts.Selected != 0 || counts.Total != 2 || counts.Read != 1 {
		t.Fatalf("counts %+v %v", counts, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	for _, item := range []struct {
		id        int64
		messageID int64
		text      string
	}{
		{auto.Vacancy.ID, 30, "#вакансия DevOps инженер"},
		{manual.Vacancy.ID, 20, "#вакансия дизайнер"},
	} {
		row, err := reopened.Get(ctx, item.id)
		if err != nil || row.Selected || !row.Dismissed || row.Text != item.text {
			t.Fatalf("reopened %+v %v", row, err)
		}
		again, err := reopened.InsertVacancy(ctx, Incoming{
			MessageID: item.messageID, ChatID: -1002941121338, Text: item.text + " правка",
			Link:        "https://t.me/c/2941121338/" + strconv.FormatInt(item.messageID, 10),
			MessageUnix: 400, MatchedRoles: []string{"DevOps"}, Now: now.Add(time.Hour), AutoSelect: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if again.Created || !again.HardDuplicate || again.Vacancy.Selected || !again.Vacancy.Dismissed || again.Vacancy.Text != item.text {
			t.Fatalf("ingest restored %+v", again)
		}
	}
	selected, err = reopened.List(ctx, ViewSelected, 10, 0)
	if err != nil || len(selected) != 0 {
		t.Fatalf("selected after ingest %+v %v", selected, err)
	}

	restored, err := reopened.Select(ctx, auto.Vacancy.ID)
	if err != nil || !restored.Selected || restored.Dismissed || restored.SelectionSource != SelectionManual {
		t.Fatalf("add back %+v %v", restored, err)
	}
	seen, err := reopened.InsertVacancy(ctx, Incoming{
		MessageID: 30, ChatID: -1002941121338, Text: "ignored",
		Link: "https://t.me/c/2941121338/30", MessageUnix: 500,
		MatchedRoles: []string{"DevOps"}, Now: now.Add(2 * time.Hour), AutoSelect: true,
	})
	if err != nil || !seen.HardDuplicate || !seen.Vacancy.Selected || seen.Vacancy.Dismissed || seen.Vacancy.SelectionSource != SelectionManual {
		t.Fatalf("add back did not stick %+v %v", seen, err)
	}
	removed, err := reopened.Unselect(ctx, auto.Vacancy.ID)
	if err != nil || removed.Selected || !removed.Dismissed {
		t.Fatalf("second removal %+v %v", removed, err)
	}
	seen, err = reopened.InsertVacancy(ctx, Incoming{
		MessageID: 30, ChatID: -1002941121338, Text: "ignored",
		Link: "https://t.me/c/2941121338/30", MessageUnix: 600,
		MatchedRoles: []string{"DevOps"}, Now: now.Add(3 * time.Hour), AutoSelect: true,
	})
	if err != nil || seen.Vacancy.Selected || !seen.Vacancy.Dismissed {
		t.Fatalf("second removal restored %+v %v", seen, err)
	}
	if version := userVersion(t, path); version != 3 {
		t.Fatalf("user_version %d", version)
	}
}

func TestMigrateV2AddsDismissalWithoutReselecting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v2.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE vacancies (
  id INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL UNIQUE,
  chat_id INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  text TEXT NOT NULL,
  link TEXT NOT NULL,
  message_unix INTEGER NOT NULL,
  matched_roles TEXT NOT NULL,
  status TEXT NOT NULL,
  first_seen_unix INTEGER NOT NULL,
  last_seen_unix INTEGER NOT NULL,
  duplicate_of INTEGER,
  selected INTEGER NOT NULL DEFAULT 0,
  selection_source TEXT NOT NULL DEFAULT ''
);
INSERT INTO vacancies (
  message_id, chat_id, content_hash, text, link, message_unix, matched_roles,
  status, first_seen_unix, last_seen_unix, selected, selection_source
) VALUES
  (1, -100, 'a', '#вакансия DevOps', 'https://t.me/c/1/1', 10, '["DevOps"]', 'new', 10, 10, 1, 'auto'),
  (2, -100, 'b', '#вакансия дизайнер', 'https://t.me/c/1/2', 11, '[]', 'new', 11, 11, 0, '');
PRAGMA user_version = 2;
`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	selected, err := st.List(ctx, ViewSelected, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].MessageID != 1 || selected[0].Dismissed {
		t.Fatalf("kept auto %+v", selected)
	}
	all, err := st.List(ctx, ViewAll, 10, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("all %+v %v", all, err)
	}
	var plain Vacancy
	for _, row := range all {
		if row.MessageID == 2 {
			plain = row
		}
	}
	if plain.Selected || plain.Dismissed {
		t.Fatalf("unselected post was rewritten %+v", plain)
	}
	removed, err := st.Unselect(ctx, selected[0].ID)
	if err != nil || removed.Selected || !removed.Dismissed {
		t.Fatalf("unselect %+v %v", removed, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	again, err := reopened.InsertVacancy(ctx, Incoming{
		MessageID: 1, ChatID: -100, Text: "#вакансия DevOps", Link: "https://t.me/c/1/1",
		MessageUnix: 10, MatchedRoles: []string{"DevOps"}, Now: time.Unix(20, 0), AutoSelect: true,
	})
	if err != nil || !again.HardDuplicate || again.Vacancy.Selected || !again.Vacancy.Dismissed {
		t.Fatalf("migrated row restored %+v %v", again, err)
	}
	if version := userVersion(t, path); version != 3 {
		t.Fatalf("user_version %d", version)
	}
}

func userVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "v.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}
