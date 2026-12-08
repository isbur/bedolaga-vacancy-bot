package store

import (
	"context"
	"path/filepath"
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
		MessageUnix: 1_700_000_000, MatchedRoles: []string{"DevOps"}, Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Created || first.SoftDuplicate || first.HardDuplicate || first.Vacancy.Status != StatusNew {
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
		MessageUnix: 1_700_000_100, MatchedRoles: []string{"DevOps"}, Now: later,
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
	if soft.Vacancy.Status != StatusArchived {
		t.Fatalf("status %s", soft.Vacancy.Status)
	}

	other, err := st.InsertVacancy(ctx, Incoming{
		MessageID: 300, ChatID: -1002941121338, Text: "#вакансия системный администратор банка",
		Link: "https://t.me/c/2941121338/300", MessageUnix: 1_700_000_200,
		MatchedRoles: []string{"системный администратор"}, Now: later,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !other.Created || other.SoftDuplicate || other.Vacancy.Status != StatusNew || other.Vacancy.DuplicateOf != nil {
		t.Fatalf("other %+v", other)
	}

	listed, err := st.List(ctx, StatusNew, 20, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 {
		t.Fatalf("new feed len %d", len(listed))
	}
	if listed[0].MessageID != 300 || listed[1].MessageID != 100 {
		t.Fatalf("order %+v %+v", listed[0].MessageID, listed[1].MessageID)
	}
	all, err := st.List(ctx, "all", 20, 0)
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

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "v.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}
