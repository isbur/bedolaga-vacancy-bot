package links

import "testing"

func TestMessageLinkMatchesPython(t *testing.T) {
	link, err := MessageLink(DefaultChatID, TopicTopMsgID)
	if err != nil {
		t.Fatal(err)
	}
	if link != "https://t.me/c/2941121338/513068" {
		t.Fatalf("link = %s", link)
	}
	id, err := ChannelID(DefaultChatID)
	if err != nil {
		t.Fatal(err)
	}
	if id != 2941121338 {
		t.Fatalf("channel id = %d", id)
	}
}

func TestNormalizePositiveInternalID(t *testing.T) {
	got, err := NormalizeChatID(2941121338)
	if err != nil {
		t.Fatal(err)
	}
	if got != DefaultChatID {
		t.Fatalf("got %d", got)
	}
	same, err := NormalizeChatID(DefaultChatID)
	if err != nil || same != DefaultChatID {
		t.Fatalf("marked id: %d %v", same, err)
	}
}

func TestRejectBasicGroup(t *testing.T) {
	if _, err := MessageLink(-12345, 1); err == nil {
		t.Fatal("expected error")
	}
	if _, err := MessageLink(DefaultChatID, 0); err == nil {
		t.Fatal("expected error")
	}
	if _, err := NormalizeChatID(0); err == nil {
		t.Fatal("expected error")
	}
}
