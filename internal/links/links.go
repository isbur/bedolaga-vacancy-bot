// Package links builds private-chat permalinks of the form
// https://t.me/c/<internal>/<message>, matching vacancy_digest.links.
package links

import (
	"fmt"
	"strconv"
	"strings"
)

// DefaultChatID is the production supergroup (-100… form).
const DefaultChatID int64 = -1002941121338

// TopicTopMsgID is the forum topic searched in production.
// The same number appears in the example t.me link; there it is a message id,
// here it is messages.search top_msg_id.
const TopicTopMsgID = 513068

// NormalizeChatID accepts a marked id (-100…) or the positive t.me/c internal id.
func NormalizeChatID(value int64) (int64, error) {
	if value == 0 {
		return 0, fmt.Errorf("chat_id must not be 0")
	}
	if value > 0 {
		marked, err := strconv.ParseInt("-100"+strconv.FormatInt(value, 10), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("chat_id: %w", err)
		}
		return marked, nil
	}
	return value, nil
}

// ChannelID strips the -100 prefix used by Bot API / MTProto channel ids.
func ChannelID(chatID int64) (int64, error) {
	marked, err := NormalizeChatID(chatID)
	if err != nil {
		return 0, err
	}
	text := strconv.FormatInt(marked, 10)
	if !strings.HasPrefix(text, "-100") {
		return 0, fmt.Errorf("chat %d is not a private supergroup/channel id", marked)
	}
	internal := text[4:]
	if internal == "" {
		return 0, fmt.Errorf("chat %d has no t.me/c id", marked)
	}
	id, err := strconv.ParseInt(internal, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("chat %d has no t.me/c id", marked)
	}
	return id, nil
}

func privateInternalID(chatID int64) (string, error) {
	id, err := ChannelID(chatID)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(id, 10), nil
}

// MessageLink returns https://t.me/c/<internal>/<messageID>.
func MessageLink(chatID, messageID int64) (string, error) {
	if messageID <= 0 {
		return "", fmt.Errorf("message_id must be a positive integer")
	}
	internal, err := privateInternalID(chatID)
	if err != nil {
		return "", err
	}
	return "https://t.me/c/" + internal + "/" + strconv.FormatInt(messageID, 10), nil
}
