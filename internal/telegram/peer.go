package telegram

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
	"github.com/isbur/bedolaga-vacancy-bot/internal/links"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

const (
	metaPeerChannel = "peer_channel_id"
	metaPeerHash    = "peer_access_hash"
)

func resolvePeer(ctx context.Context, api *tg.Client, st *store.Store, cfg config.Config) (tg.InputPeerClass, bool, error) {
	channelID, err := links.ChannelID(cfg.ChatID)
	if err != nil {
		return nil, false, err
	}
	if peer, ok, err := cachedPeer(ctx, st, channelID); err != nil || ok {
		return peer, ok, err
	}
	hash, err := findChannel(ctx, api, channelID, time.Duration(cfg.Search.FloodWaitMaxSeconds)*time.Second)
	if err != nil {
		return nil, false, err
	}
	if err := st.SetMeta(ctx, metaPeerChannel, strconv.FormatInt(channelID, 10)); err != nil {
		return nil, false, err
	}
	if err := st.SetMeta(ctx, metaPeerHash, strconv.FormatInt(hash, 10)); err != nil {
		return nil, false, err
	}
	return &tg.InputPeerChannel{ChannelID: channelID, AccessHash: hash}, false, nil
}

func cachedPeer(ctx context.Context, st *store.Store, channelID int64) (tg.InputPeerClass, bool, error) {
	rawID, ok, err := st.Meta(ctx, metaPeerChannel)
	if err != nil || !ok {
		return nil, false, err
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id != channelID {
		return nil, false, err
	}
	rawHash, ok, err := st.Meta(ctx, metaPeerHash)
	if err != nil || !ok {
		return nil, false, err
	}
	hash, err := strconv.ParseInt(rawHash, 10, 64)
	if err != nil {
		return nil, false, err
	}
	return &tg.InputPeerChannel{ChannelID: channelID, AccessHash: hash}, true, nil
}

func clearPeer(ctx context.Context, st *store.Store) {
	_ = st.SetMeta(ctx, metaPeerChannel, "")
	_ = st.SetMeta(ctx, metaPeerHash, "")
}

func stalePeer(err error) bool {
	return tgerr.Is(err, "CHANNEL_INVALID", "PEER_ID_INVALID")
}

func findChannel(ctx context.Context, api *tg.Client, channelID int64, maxWait time.Duration) (int64, error) {
	for _, folder := range []int{0, 1} {
		hash, ok, err := scanFolder(ctx, api, channelID, folder, maxWait)
		if err != nil {
			return 0, err
		}
		if ok {
			return hash, nil
		}
	}
	return 0, fmt.Errorf("чат не найден среди диалогов (channel_id=%d). Аккаунт должен уже состоять в чате; клиент никуда не вступает и ничего не отправляет", channelID)
}

func scanFolder(ctx context.Context, api *tg.Client, channelID int64, folder int, maxWait time.Duration) (int64, bool, error) {
	var (
		offsetDate int
		offsetID   int
		offsetPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
	)
	seen := map[string]struct{}{}
	for page := 0; page < 40; page++ {
		req := &tg.MessagesGetDialogsRequest{
			OffsetDate: offsetDate,
			OffsetID:   offsetID,
			OffsetPeer: offsetPeer,
			Limit:      100,
		}
		if folder != 0 {
			req.SetFolderID(folder)
		}
		var res tg.MessagesDialogsClass
		err := retryFlood(ctx, maxWait, func() error {
			var callErr error
			res, callErr = api.MessagesGetDialogs(ctx, req)
			return callErr
		})
		if err != nil {
			return 0, false, err
		}
		modified, ok := res.AsModified()
		if !ok {
			return 0, false, nil
		}
		idx := indexPeers(modified.GetChats(), modified.GetUsers())
		if hash, found := idx.channels[channelID]; found {
			return hash, true, nil
		}
		dialogs := modified.GetDialogs()
		if len(dialogs) == 0 || len(dialogs) < 100 {
			return 0, false, nil
		}
		nextPeer, nextID, nextDate, ok := lastOffset(dialogs, modified.GetMessages(), idx)
		if !ok {
			return 0, false, nil
		}
		key := fmt.Sprintf("%d:%d:%d", folder, nextID, nextDate)
		if _, dup := seen[key]; dup {
			return 0, false, nil
		}
		seen[key] = struct{}{}
		offsetPeer, offsetID, offsetDate = nextPeer, nextID, nextDate
	}
	return 0, false, nil
}

type peerIndex struct {
	channels map[int64]int64
	users    map[int64]int64
}

func indexPeers(chats []tg.ChatClass, users []tg.UserClass) peerIndex {
	idx := peerIndex{channels: map[int64]int64{}, users: map[int64]int64{}}
	for _, chat := range chats {
		ch, ok := chat.(*tg.Channel)
		if !ok {
			continue
		}
		hash, ok := ch.GetAccessHash()
		if !ok {
			continue
		}
		idx.channels[ch.ID] = hash
	}
	for _, user := range users {
		u, ok := user.(*tg.User)
		if !ok {
			continue
		}
		hash, ok := u.GetAccessHash()
		if !ok {
			continue
		}
		idx.users[u.ID] = hash
	}
	return idx
}

func lastOffset(dialogs []tg.DialogClass, messages []tg.MessageClass, idx peerIndex) (tg.InputPeerClass, int, int, bool) {
	dates := map[int]int{}
	for _, msg := range messages {
		switch m := msg.(type) {
		case *tg.Message:
			dates[m.ID] = m.Date
		case *tg.MessageService:
			dates[m.ID] = m.Date
		}
	}
	for i := len(dialogs) - 1; i >= 0; i-- {
		d, ok := dialogs[i].(*tg.Dialog)
		if !ok {
			continue
		}
		peer, ok := inputPeer(d.Peer, idx)
		if !ok {
			continue
		}
		return peer, d.TopMessage, dates[d.TopMessage], true
	}
	return nil, 0, 0, false
}

func inputPeer(peer tg.PeerClass, idx peerIndex) (tg.InputPeerClass, bool) {
	switch p := peer.(type) {
	case *tg.PeerChannel:
		hash, ok := idx.channels[p.ChannelID]
		if !ok {
			return nil, false
		}
		return &tg.InputPeerChannel{ChannelID: p.ChannelID, AccessHash: hash}, true
	case *tg.PeerUser:
		hash, ok := idx.users[p.UserID]
		if !ok {
			return nil, false
		}
		return &tg.InputPeerUser{UserID: p.UserID, AccessHash: hash}, true
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: p.ChatID}, true
	default:
		return nil, false
	}
}
