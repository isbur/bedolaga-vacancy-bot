package ingest

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/filter"
	"github.com/isbur/bedolaga-vacancy-bot/internal/links"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

func TestApplyDoesNotRestoreDismissed(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "v.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	filters, err := filter.Compile([]string{"вакансия"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	devops := "#вакансия\nИщем DevOps-инженера."
	plain := "#вакансия\nИщем дизайнера интерфейсов."
	hits := []Hit{
		{MessageID: 30, Unix: 300, Text: devops},
		{MessageID: 20, Unix: 200, Text: plain},
	}
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	stats, err := Apply(ctx, st, filters, links.DefaultChatID, hits, now)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Found != 2 || stats.Added != 2 {
		t.Fatalf("first %+v", stats)
	}
	selected, err := st.List(ctx, store.ViewSelected, 10, 0)
	if err != nil || len(selected) != 1 || selected[0].MessageID != 30 {
		t.Fatalf("selected %+v %v", selected, err)
	}
	all, err := st.List(ctx, store.ViewAll, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var plainID int64
	for _, row := range all {
		if row.MessageID == 20 {
			plainID = row.ID
		}
	}
	if plainID == 0 {
		t.Fatal("plain post missing")
	}
	if _, err := st.Select(ctx, plainID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Unselect(ctx, selected[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Unselect(ctx, plainID); err != nil {
		t.Fatal(err)
	}

	stats, err = Apply(ctx, st, filters, links.DefaultChatID, hits, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if stats.Added != 0 {
		t.Fatalf("second pass added %d", stats.Added)
	}
	selected, err = st.List(ctx, store.ViewSelected, 10, 0)
	if err != nil || len(selected) != 0 {
		t.Fatalf("restored %+v %v", selected, err)
	}
	all, err = st.List(ctx, store.ViewAll, 10, 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("all %+v %v", all, err)
	}
	for _, row := range all {
		if row.Selected || !row.Dismissed || row.Status == store.StatusArchived {
			t.Fatalf("row %+v", row)
		}
		if row.MessageID == 30 && row.Text != devops {
			t.Fatalf("text rewritten %q", row.Text)
		}
		if row.MessageID == 20 && row.Text != plain {
			t.Fatalf("text rewritten %q", row.Text)
		}
	}
}
