// Package ingest turns searched messages into vacancy rows.
package ingest

import (
	"context"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/filter"
	"github.com/isbur/bedolaga-vacancy-bot/internal/links"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

// Hit is one message returned by the topic search.
type Hit struct {
	MessageID int64
	Unix      int64
	Text      string
}

// Stats counts one page.
type Stats struct {
	Examined int
	Found    int
	Added    int
}

// Apply stores every hit that carries the vacancy hashtag. Role matches are
// marked selected automatically. The cursor is the caller's job: every hit is
// examined, including ones without the hashtag, so the checkpoint can move past them.
func Apply(ctx context.Context, st *store.Store, filters *filter.Filters, chatID int64, hits []Hit, now time.Time) (Stats, error) {
	var stats Stats
	for _, hit := range hits {
		stats.Examined++
		if hit.MessageID <= 0 {
			continue
		}
		matched, err := filters.MatchText(hit.Text)
		if err != nil {
			return stats, err
		}
		if len(matched.Hashtags) == 0 {
			continue
		}
		link, err := links.MessageLink(chatID, hit.MessageID)
		if err != nil {
			return stats, err
		}
		stats.Found++
		// AutoSelect applies only when the row is new. A post removed from
		// the selected view stays out: the store keeps a dismissal on that message.
		outcome, err := st.InsertVacancy(ctx, store.Incoming{
			MessageID:    hit.MessageID,
			ChatID:       chatID,
			Text:         hit.Text,
			Link:         link,
			MessageUnix:  hit.Unix,
			MatchedRoles: matched.Roles,
			Now:          now,
			AutoSelect:   len(matched.Roles) > 0,
		})
		if err != nil {
			return stats, err
		}
		if outcome.Created && !outcome.SoftDuplicate {
			stats.Added++
		}
	}
	return stats, nil
}
