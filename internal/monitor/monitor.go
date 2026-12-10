// Package monitor walks topic search pages into SQLite and advances the cursor
// only across ids that were actually processed.
package monitor

import (
	"context"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/cursor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/filter"
	"github.com/isbur/bedolaga-vacancy-bot/internal/ingest"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

// PageQuery is one messages.search window.
type PageQuery struct {
	MinID    int
	OffsetID int
	MinDate  int
	Limit    int
}

// Page is the raw result of one search call.
type Page struct {
	Hits         []ingest.Hit
	RawCount     int
	ReachedFloor bool
}

// Fetcher loads a page. Tests stub it; Telegram implements it.
type Fetcher func(ctx context.Context, q PageQuery) (Page, error)

// Result is the aggregate of one Run.
type Result struct {
	Examined int
	Found    int
	Added    int
}

// Run fetches at most maxPages, ingests matches, and persists the cursor after
// every successful page so a later failure does not skip finished work.
func Run(
	ctx context.Context,
	st *store.Store,
	filters *filter.Filters,
	chatID int64,
	cur cursor.State,
	now time.Time,
	lookbackHours, pageLimit, maxPages int,
	fetch Fetcher,
) (Result, error) {
	var result Result
	if pageLimit < 1 {
		pageLimit = 100
	}
	if maxPages < 1 {
		maxPages = 1
	}
	minDate := dateFloor(cur, now, lookbackHours)
	if cur.MessageID == 0 && cur.MinUnix == 0 && minDate > 0 {
		cur.MinUnix = int64(minDate)
	}

	for page := 0; page < maxPages; page++ {
		head := page == 0
		offset := 0
		if !head {
			if cur.BackfillBefore <= cur.MessageID {
				break
			}
			offset = int(cur.BackfillBefore)
		}
		minID := int(cur.MessageID)
		batch, err := fetch(ctx, PageQuery{MinID: minID, OffsetID: offset, MinDate: minDate, Limit: pageLimit})
		if err != nil {
			return result, err
		}
		fresh := above(batch.Hits, cur.MessageID)
		stats, err := ingest.Apply(ctx, st, filters, chatID, fresh, now)
		result.Examined += stats.Examined
		result.Found += stats.Found
		result.Added += stats.Added
		if err != nil {
			return result, err
		}
		truncated := batch.RawCount >= pageLimit && !batch.ReachedFloor
		cur = cursor.Apply(cur, cursor.Batch{Messages: toMsgs(fresh), Truncated: truncated}, head)
		if cur.MessageID == 0 && cur.BackfillBefore > 0 && cur.MinUnix == 0 && minDate > 0 {
			cur.MinUnix = int64(minDate)
		}
		if cur.BackfillBefore == 0 {
			cur.MinUnix = 0
		}
		if err := st.SaveCursor(ctx, cur); err != nil {
			return result, err
		}
		if head && !truncated {
			break
		}
		if !head && !truncated {
			break
		}
	}
	return result, nil
}

func dateFloor(cur cursor.State, now time.Time, lookbackHours int) int {
	if cur.MessageID > 0 {
		return 0
	}
	if cur.MinUnix > 0 {
		return int(cur.MinUnix)
	}
	if lookbackHours < 1 {
		return 0
	}
	return int(now.Add(-time.Duration(lookbackHours) * time.Hour).Unix())
}

func above(hits []ingest.Hit, minID int64) []ingest.Hit {
	out := make([]ingest.Hit, 0, len(hits))
	for _, hit := range hits {
		if hit.MessageID > minID {
			out = append(out, hit)
		}
	}
	return out
}

func toMsgs(hits []ingest.Hit) []cursor.Msg {
	out := make([]cursor.Msg, len(hits))
	for i, hit := range hits {
		out[i] = cursor.Msg{ID: hit.MessageID, Unix: hit.Unix}
	}
	return out
}
