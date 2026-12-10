package cursor

import "testing"

func TestShortHeadCompletes(t *testing.T) {
	got := Apply(State{}, Batch{Messages: []Msg{{ID: 10, Unix: 100}, {ID: 8, Unix: 80}}}, true)
	if got.MessageID != 10 || got.MessageUnix != 100 || got.BackfillBefore != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestTruncatedHeadDoesNotSkipTheGap(t *testing.T) {
	head := Apply(State{}, Batch{
		Messages:  []Msg{{ID: 100, Unix: 500}, {ID: 90, Unix: 400}},
		Truncated: true,
	}, true)
	if head.MessageID != 0 || head.BackfillBefore != 90 || head.SeenHighID != 100 {
		t.Fatalf("head %+v", head)
	}
	// A later head page of the same newest ids must not pull the backfill up.
	again := Apply(head, Batch{
		Messages:  []Msg{{ID: 100, Unix: 500}, {ID: 95, Unix: 450}},
		Truncated: true,
	}, true)
	if again.BackfillBefore != 90 || again.MessageID != 0 {
		t.Fatalf("again %+v", again)
	}
	done := Apply(again, Batch{Messages: []Msg{{ID: 40, Unix: 200}, {ID: 30, Unix: 100}}}, false)
	if done.MessageID != 100 || done.MessageUnix != 500 || done.BackfillBefore != 0 || done.SeenHighID != 0 {
		t.Fatalf("done %+v", done)
	}
}

func TestTruncatedBackfillWalksDown(t *testing.T) {
	s := State{BackfillBefore: 90, SeenHighID: 100, SeenHighUnix: 500}
	next := Apply(s, Batch{Messages: []Msg{{ID: 80, Unix: 300}, {ID: 70, Unix: 250}}, Truncated: true}, false)
	if next.MessageID != 0 || next.BackfillBefore != 70 || next.SeenHighID != 100 {
		t.Fatalf("%+v", next)
	}
}

func TestEmptyShortHeadKeepsCheckpoint(t *testing.T) {
	s := State{MessageID: 10, MessageUnix: 50}
	got := Apply(s, Batch{}, true)
	if got.MessageID != 10 || got.MessageUnix != 50 || got.BackfillBefore != 0 {
		t.Fatalf("%+v", got)
	}
}
