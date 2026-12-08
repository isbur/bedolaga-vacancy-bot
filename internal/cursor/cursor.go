// Package cursor tracks how far a newest-first topic search has walked.
//
// MessageID is the last id that is fully covered: every newer search hit has
// been processed. While a window is larger than one page, BackfillBefore is
// the next messages.search offset and MessageID stays put so the gap is not
// skipped.
package cursor

// State is stored in SQLite meta, not in a side JSON file.
type State struct {
	MessageID      int64
	MessageUnix    int64
	BackfillBefore int64
	SeenHighID     int64
	SeenHighUnix   int64
	// MinUnix is the lookback floor pinned while the first window is still
	// being walked. Zero once MessageID is established.
	MinUnix int64
}

// Msg is one fetched message id.
type Msg struct {
	ID   int64
	Unix int64
}

// Batch is one messages.search page after the caller has dropped ids that are
// already covered by MessageID.
type Batch struct {
	Messages  []Msg
	Truncated bool
}

// Apply merges one page. head is the offset-zero page of newest messages.
func Apply(s State, b Batch, head bool) State {
	highID, highUnix := s.SeenHighID, s.SeenHighUnix
	var oldest int64
	has := false
	for _, m := range b.Messages {
		if m.ID <= 0 {
			continue
		}
		if m.ID > highID {
			highID = m.ID
			highUnix = m.Unix
		}
		if !has || m.ID < oldest {
			oldest = m.ID
			has = true
		}
	}

	// A short head page is the whole remaining window, so any in-progress
	// backfill is finished too.
	if head && !b.Truncated {
		return complete(s, highID, highUnix)
	}

	s.SeenHighID = highID
	s.SeenHighUnix = highUnix
	if !b.Truncated {
		return complete(s, highID, highUnix)
	}
	// Never move the backfill cursor forward: the head page is fetched again
	// on the next run and must not undo progress toward older ids.
	if has && (s.BackfillBefore == 0 || oldest < s.BackfillBefore) {
		s.BackfillBefore = oldest
	}
	return s
}

func complete(s State, highID, highUnix int64) State {
	if highID > s.MessageID {
		s.MessageID = highID
		s.MessageUnix = highUnix
	}
	s.BackfillBefore = 0
	s.SeenHighID = 0
	s.SeenHighUnix = 0
	s.MinUnix = 0
	return s
}
