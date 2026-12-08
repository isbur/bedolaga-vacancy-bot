package monitor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/cursor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/filter"
	"github.com/isbur/bedolaga-vacancy-bot/internal/ingest"
	"github.com/isbur/bedolaga-vacancy-bot/internal/links"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

func TestRunFiltersDedupsAndCompletesCursor(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	filters, err := filter.Compile([]string{"вакансия"}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	devops := "#вакансия\nИщем DevOps-инженера."
	repost := "🔥 #ВАКАНСИЯ ищем devops инженера https://example.com/x @hr_team"
	docker := "#вакансия\nИщем backend. Стек: Docker, Kubernetes, Ansible."
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	pages := []Page{
		{
			Hits: []ingest.Hit{
				{MessageID: 30, Unix: 300, Text: devops},
				{MessageID: 20, Unix: 200, Text: docker},
			},
			RawCount: 2,
		},
		{
			Hits: []ingest.Hit{
				{MessageID: 10, Unix: 100, Text: repost},
			},
			RawCount: 1,
		},
	}
	var calls []PageQuery
	fetch := func(_ context.Context, q PageQuery) (Page, error) {
		calls = append(calls, q)
		p := pages[0]
		pages = pages[1:]
		return p, nil
	}
	// page_limit 2 makes the first page truncated and forces a backfill page.
	result, err := Run(ctx, st, filters, links.DefaultChatID, cursor.State{}, now, 48, 2, 5, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if result.Found != 2 || result.Added != 1 {
		t.Fatalf("result %+v", result)
	}
	if len(calls) != 2 || calls[0].OffsetID != 0 || calls[1].OffsetID == 0 {
		t.Fatalf("calls %+v", calls)
	}
	cur, err := st.LoadCursor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cur.MessageID != 30 || cur.BackfillBefore != 0 {
		t.Fatalf("cursor %+v", cur)
	}
	newRows, err := st.List(ctx, store.StatusNew, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(newRows) != 1 || newRows[0].MessageID != 30 {
		t.Fatalf("new %+v", newRows)
	}
	all, err := st.List(ctx, "all", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("stored %d, docker-only post must be absent", len(all))
	}
	if all[1].MessageID != 10 || all[1].DuplicateOf == nil {
		t.Fatalf("soft duplicate %+v", all[1])
	}

	// The next run asks only for ids above the checkpoint and adds nothing.
	pages = []Page{{RawCount: 0}}
	calls = nil
	result, err = Run(ctx, st, filters, links.DefaultChatID, cur, now.Add(time.Hour), 48, 2, 5, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if result.Added != 0 || len(calls) != 1 || calls[0].MinID != 30 || calls[0].MinDate != 0 {
		t.Fatalf("second %+v calls %+v", result, calls)
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "v.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}
