package app

import (
	"context"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/schedule"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

// VacancyJSON is the HTTP/CLI shape of one vacancy. It has no secrets.
type VacancyJSON struct {
	ID              int64    `json:"id"`
	MessageID       int64    `json:"message_id"`
	ChatID          int64    `json:"chat_id"`
	Text            string   `json:"text"`
	Link            string   `json:"link"`
	MessageAt       string   `json:"message_at"`
	MatchedRoles    []string `json:"matched_roles"`
	Status          string   `json:"status"`
	Selected        bool     `json:"selected"`
	SelectionSource string   `json:"selection_source"`
	FirstSeenAt     string   `json:"first_seen_at"`
	LastSeenAt      string   `json:"last_seen_at"`
	DuplicateOf     *int64   `json:"duplicate_of,omitempty"`
}

// RunJSON is one search run.
type RunJSON struct {
	ID         int64  `json:"id"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Status     string `json:"status"`
	Found      int    `json:"found"`
	Added      int    `json:"added"`
	Error      string `json:"error,omitempty"`
}

// StatusJSON is the status screen payload.
type StatusJSON struct {
	SessionFile   bool           `json:"session_file"`
	SessionOK     bool           `json:"session_ok"`
	SearchRunning bool           `json:"search_running"`
	Counts        CountsJSON     `json:"counts"`
	LastRun       *RunJSON       `json:"last_run"`
	Checkpoint    CheckpointJSON `json:"checkpoint"`
	Schedule      ScheduleJSON   `json:"schedule"`
}

// CountsJSON groups vacancy rows.
type CountsJSON struct {
	New      int `json:"new"`
	Read     int `json:"read"`
	Archived int `json:"archived"`
	Selected int `json:"selected"`
	Total    int `json:"total"`
}

// CheckpointJSON is the last successful search cursor.
type CheckpointJSON struct {
	MessageID        int64  `json:"message_id"`
	MessageAt        string `json:"message_at,omitempty"`
	BackfillBeforeID int64  `json:"backfill_before_id"`
	CatchingUp       bool   `json:"catching_up"`
}

// ScheduleJSON describes the daily ticker.
type ScheduleJSON struct {
	Timezone        string `json:"timezone"`
	Hour            int    `json:"hour"`
	Minute          int    `json:"minute"`
	LastSuccessDate string `json:"last_success_date,omitempty"`
	Due             bool   `json:"due"`
	NextAt          string `json:"next_at"`
}

// Present converts a stored vacancy into the API shape.
func (s *Service) Present(v store.Vacancy) VacancyJSON {
	return VacancyJSON{
		ID:              v.ID,
		MessageID:       v.MessageID,
		ChatID:          v.ChatID,
		Text:            v.Text,
		Link:            v.Link,
		MessageAt:       s.stamp(v.MessageUnix),
		MatchedRoles:    v.MatchedRoles,
		Status:          v.Status,
		Selected:        v.Selected,
		SelectionSource: v.SelectionSource,
		FirstSeenAt:     s.stamp(v.FirstSeenUnix),
		LastSeenAt:      s.stamp(v.LastSeenUnix),
		DuplicateOf:     v.DuplicateOf,
	}
}

// PresentRun converts a run row.
func (s *Service) PresentRun(run store.Run) RunJSON {
	view := RunJSON{
		ID:        run.ID,
		StartedAt: s.stamp(run.StartedUnix),
		Status:    run.Status,
		Found:     run.Found,
		Added:     run.Added,
		Error:     run.Error,
	}
	if run.FinishedUnix != nil {
		view.FinishedAt = s.stamp(*run.FinishedUnix)
	}
	return view
}

// Snapshot is the status payload.
func (s *Service) Snapshot(ctx context.Context) (StatusJSON, error) {
	counts, err := s.Store.Counts(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	cur, err := s.Store.LoadCursor(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	last, ok, err := s.Store.LastRun(ctx)
	if err != nil {
		return StatusJSON{}, err
	}
	sessionOK, _, err := s.Store.Meta(ctx, "session_ok")
	if err != nil {
		return StatusJSON{}, err
	}
	lastDay, _, err := s.Store.Meta(ctx, schedule.LastSuccessMetaKey)
	if err != nil {
		return StatusJSON{}, err
	}
	now := time.Now()
	next := schedule.Next(now, s.Cfg.Location, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, lastDay)
	view := StatusJSON{
		SessionFile:   SessionFile(s.Cfg.SessionPath),
		SessionOK:     sessionOK == "1",
		SearchRunning: s.Running(),
		Counts: CountsJSON{
			New: counts.New, Read: counts.Read, Archived: counts.Archived, Selected: counts.Selected, Total: counts.Total,
		},
		Checkpoint: CheckpointJSON{
			MessageID:        cur.MessageID,
			MessageAt:        s.stamp(cur.MessageUnix),
			BackfillBeforeID: cur.BackfillBefore,
			CatchingUp:       cur.BackfillBefore > cur.MessageID,
		},
		Schedule: ScheduleJSON{
			Timezone:        s.Cfg.Timezone,
			Hour:            s.Cfg.Schedule.Hour,
			Minute:          s.Cfg.Schedule.Minute,
			LastSuccessDate: lastDay,
			Due:             schedule.Due(now, s.Cfg.Location, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, lastDay),
			NextAt:          next.In(s.Cfg.Location).Format(time.RFC3339),
		},
	}
	if ok {
		run := s.PresentRun(last)
		view.LastRun = &run
	}
	return view, nil
}

func (s *Service) stamp(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).In(s.Cfg.Location).Format(time.RFC3339)
}
