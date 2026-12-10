package app

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
	"github.com/isbur/bedolaga-vacancy-bot/internal/monitor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/schedule"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
)

// ErrBusy is returned when a search is already running in this process.
var ErrBusy = errors.New("поиск уже выполняется")

// Service wires storage, the daily clock, and one search function.
type Service struct {
	Cfg   config.Config
	Store *store.Store
	Run   func(ctx context.Context) (monitor.Result, error)

	mu          sync.Mutex
	running     bool
	nextAttempt time.Time
}

// SearchNow runs one search, recording it in the runs table.
func (s *Service) SearchNow(ctx context.Context) (store.Run, error) {
	if !s.begin() {
		return store.Run{}, ErrBusy
	}
	defer s.end()
	if s.Run == nil {
		return store.Run{}, errors.New("поиск не настроен")
	}
	started := time.Now()
	id, err := s.Store.StartRun(ctx, started)
	if err != nil {
		return store.Run{}, err
	}
	result, runErr := s.Run(ctx)
	status := "ok"
	errText := ""
	if runErr != nil {
		status = "fail"
		errText = PublicError(runErr)
		log.Printf("поиск: ошибка: %s", errText)
	} else {
		log.Printf("поиск: просмотрено %d, подошло %d, добавлено %d", result.Examined, result.Found, result.Added)
	}
	finished, err := s.Store.FinishRun(ctx, id, time.Now(), status, result.Found, result.Added, errText)
	if err != nil {
		return store.Run{}, err
	}
	return finished, runErr
}

// RunDaily checks the local clock until ctx is cancelled and fires the search
// once per calendar day at schedule.hour:schedule.minute. A failed attempt is
// retried after 15 minutes. A manual search does not consume the daily slot.
func (s *Service) RunDaily(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	s.dailyOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.dailyOnce(ctx)
		}
	}
}

func (s *Service) dailyOnce(ctx context.Context) {
	if !s.nextAttempt.IsZero() && time.Now().Before(s.nextAttempt) {
		return
	}
	last, _, err := s.Store.Meta(ctx, schedule.LastSuccessMetaKey)
	if err != nil {
		log.Printf("расписание: %v", err)
		return
	}
	now := time.Now()
	if !schedule.Due(now, s.Cfg.Location, s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, last) {
		return
	}
	log.Printf("ежедневный поиск %02d:%02d %s", s.Cfg.Schedule.Hour, s.Cfg.Schedule.Minute, s.Cfg.Timezone)
	if _, err := s.SearchNow(ctx); err != nil {
		if errors.Is(err, ErrBusy) {
			return
		}
		s.nextAttempt = time.Now().Add(15 * time.Minute)
		log.Printf("ежедневный поиск не удался, повтор не раньше %s", s.nextAttempt.Format(time.RFC3339))
		return
	}
	s.nextAttempt = time.Time{}
	day := schedule.Date(time.Now(), s.Cfg.Location)
	if err := s.Store.SetMeta(ctx, schedule.LastSuccessMetaKey, day); err != nil {
		log.Printf("не удалось записать день запуска: %v", err)
	}
}

// Running reports whether a search holds the process lock.
func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Service) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *Service) end() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

var secretRE = regexp.MustCompile(`(?i)(tg://\S+|socks5h?://\S+)`)

// PublicError shortens an error and strips login URLs and proxy URLs.
func PublicError(err error) string {
	if err == nil {
		return ""
	}
	text := secretRE.ReplaceAllString(err.Error(), "[скрыто]")
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}

// SessionFile reports whether a non-empty gotd session file is present.
func SessionFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0 && !info.IsDir()
}
