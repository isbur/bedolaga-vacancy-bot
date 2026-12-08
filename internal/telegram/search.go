package telegram

import (
	"context"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
	"github.com/isbur/bedolaga-vacancy-bot/internal/filter"
	"github.com/isbur/bedolaga-vacancy-bot/internal/ingest"
	"github.com/isbur/bedolaga-vacancy-bot/internal/monitor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

// RunSearch connects, searches the configured forum topic for the server-side
// query (production: #вакансия with top_msg_id), then applies the local role
// filter and writes SQLite. It does not send messages.
func RunSearch(ctx context.Context, cfg config.Config, st *store.Store) (monitor.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var result monitor.Result
	err := withClient(ctx, cfg, nil, func(ctx context.Context, api *tg.Client, client *telegram.Client) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if !status.Authorized {
			_ = st.SetMeta(ctx, "session_ok", "0")
			return ErrUnauthorized
		}
		if err := st.SetMeta(ctx, "session_ok", "1"); err != nil {
			return err
		}
		filters, err := cfg.Filters()
		if err != nil {
			return err
		}
		peer, fromCache, err := resolvePeer(ctx, api, st, cfg)
		if err != nil {
			return err
		}
		result, err = searchWithPeer(ctx, api, st, cfg, filters, peer)
		if err != nil && fromCache && stalePeer(err) {
			clearPeer(ctx, st)
			peer, _, err = resolvePeer(ctx, api, st, cfg)
			if err != nil {
				return err
			}
			result, err = searchWithPeer(ctx, api, st, cfg, filters, peer)
		}
		return err
	})
	return result, err
}

func searchWithPeer(
	ctx context.Context,
	api *tg.Client,
	st *store.Store,
	cfg config.Config,
	filters *filter.Filters,
	peer tg.InputPeerClass,
) (monitor.Result, error) {
	cur, err := st.LoadCursor(ctx)
	if err != nil {
		return monitor.Result{}, err
	}
	return monitor.Run(
		ctx,
		st,
		filters,
		cfg.ChatID,
		cur,
		time.Now(),
		cfg.Search.LookbackHours,
		cfg.Search.PageLimit,
		cfg.Search.MaxPages,
		func(ctx context.Context, q monitor.PageQuery) (monitor.Page, error) {
			return searchPage(ctx, api, peer, cfg, q)
		},
	)
}

func searchPage(ctx context.Context, api *tg.Client, peer tg.InputPeerClass, cfg config.Config, q monitor.PageQuery) (monitor.Page, error) {
	req := &tg.MessagesSearchRequest{
		Peer:     peer,
		Q:        cfg.SearchQuery,
		Filter:   &tg.InputMessagesFilterEmpty{},
		MinDate:  q.MinDate,
		OffsetID: q.OffsetID,
		Limit:    q.Limit,
		MinID:    q.MinID,
	}
	// TopMsgID limits the server search to the forum topic (production: 513068).
	req.SetTopMsgID(cfg.TopicTopMsgID)
	var res tg.MessagesMessagesClass
	err := retryFlood(ctx, time.Duration(cfg.Search.FloodWaitMaxSeconds)*time.Second, func() error {
		var callErr error
		res, callErr = api.MessagesSearch(ctx, req)
		return callErr
	})
	if err != nil {
		return monitor.Page{}, err
	}
	return mapMessages(res, int64(q.MinID)), nil
}

func mapMessages(res tg.MessagesMessagesClass, minID int64) monitor.Page {
	modified, ok := res.AsModified()
	if !ok {
		return monitor.Page{}
	}
	msgs := modified.GetMessages()
	page := monitor.Page{RawCount: len(msgs)}
	for _, msg := range msgs {
		id, unix, text, ok := messageParts(msg)
		if !ok {
			continue
		}
		if id <= minID {
			page.ReachedFloor = true
		}
		page.Hits = append(page.Hits, ingest.Hit{MessageID: id, Unix: unix, Text: text})
	}
	return page
}

func messageParts(msg tg.MessageClass) (int64, int64, string, bool) {
	switch m := msg.(type) {
	case *tg.Message:
		return int64(m.ID), int64(m.Date), m.Message, true
	case *tg.MessageService:
		return int64(m.ID), int64(m.Date), "", true
	case *tg.MessageEmpty:
		return int64(m.ID), 0, "", true
	default:
		return 0, 0, "", false
	}
}

func retryFlood(ctx context.Context, maxWait time.Duration, fn func() error) error {
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		wait, ok := tgerr.AsFloodWait(err)
		if !ok || wait <= 0 || wait > maxWait {
			return err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}
