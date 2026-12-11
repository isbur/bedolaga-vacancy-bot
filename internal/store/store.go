// Package store is the SQLite source of truth for vacancies, runs, and the search cursor.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/contenthash"
	"github.com/isbur/bedolaga-vacancy-bot/internal/cursor"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS vacancies (
  id INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL UNIQUE,
  chat_id INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  text TEXT NOT NULL,
  link TEXT NOT NULL,
  message_unix INTEGER NOT NULL,
  matched_roles TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('new', 'read', 'archived')),
  first_seen_unix INTEGER NOT NULL,
  last_seen_unix INTEGER NOT NULL,
  duplicate_of INTEGER REFERENCES vacancies(id),
  selected INTEGER NOT NULL DEFAULT 0,
  selection_source TEXT NOT NULL DEFAULT '',
  dismissed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_vacancies_hash ON vacancies(content_hash);
CREATE INDEX IF NOT EXISTS idx_vacancies_status_date ON vacancies(status, message_unix DESC);

CREATE TABLE IF NOT EXISTS runs (
  id INTEGER PRIMARY KEY,
  started_unix INTEGER NOT NULL,
  finished_unix INTEGER,
  status TEXT NOT NULL CHECK (status IN ('running', 'ok', 'fail')),
  found INTEGER NOT NULL DEFAULT 0,
  added INTEGER NOT NULL DEFAULT 0,
  error TEXT
);

CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

const vacancyCols = `id, message_id, chat_id, content_hash, text, link, message_unix, matched_roles, status, first_seen_unix, last_seen_unix, duplicate_of, selected, selection_source, dismissed`

// Status values stored on a vacancy.
const (
	StatusNew      = "new"
	StatusRead     = "read"
	StatusArchived = "archived"
)

// Views for the PWA. Selected is the automatic DevOps filter plus manual adds,
// except posts the user removed. Removal sets dismissed and survives ingest.
const (
	ViewSelected = "selected"
	ViewAll      = "all"
)

// How a post entered the selected view.
const (
	SelectionAuto   = "auto"
	SelectionManual = "manual"
)

// Vacancy is one stored post.
type Vacancy struct {
	ID              int64
	MessageID       int64
	ChatID          int64
	ContentHash     string
	Text            string
	Link            string
	MessageUnix     int64
	MatchedRoles    []string
	Status          string
	FirstSeenUnix   int64
	LastSeenUnix    int64
	DuplicateOf     *int64
	Selected        bool
	SelectionSource string
	// Dismissed is the user's veto of the selected view. It is independent of
	// selected=0, which is also how a post that was never chosen is stored.
	// InsertVacancy will not auto-select a dismissed row again. Select clears it.
	Dismissed bool
}

// Incoming is a role-matched message ready to insert.
type Incoming struct {
	MessageID    int64
	ChatID       int64
	Text         string
	Link         string
	MessageUnix  int64
	MatchedRoles []string
	Now          time.Time
	// AutoSelect marks a new non-duplicate role match for the selected view.
	// Soft duplicates stay unselected so near-reposts do not crowd that view.
	// A repeat of a message the user removed stays unselected: dismissed blocks it.
	AutoSelect bool
}

// Outcome describes hard (message id) and soft (content hash) dedup.
type Outcome struct {
	Vacancy       Vacancy
	Created       bool
	HardDuplicate bool
	SoftDuplicate bool
}

// Run is one search attempt.
type Run struct {
	ID           int64
	StartedUnix  int64
	FinishedUnix *int64
	Status       string
	Found        int
	Added        int
	Error        string
}

// Counts groups vacancy rows by status.
type Counts struct {
	New      int
	Read     int
	Archived int
	Selected int
	Total    int
}

// Store is a single-connection SQLite database.
type Store struct {
	db *sql.DB
}

// Open creates the file and schema. Paths are cleaned; parent directories are created.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("db_path пуст")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + abs + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version < 2 {
		if err := addVacancyColumn(db, "selected", `INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		if err := addVacancyColumn(db, "selection_source", `TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
		// Rows saved before this column existed were role matches. Soft duplicates
		// are archived and stay out of the selected view.
		if _, err := db.Exec(`
UPDATE vacancies
SET selected = 1, selection_source = 'auto'
WHERE status IN ('new', 'read') AND selected = 0`); err != nil {
			return err
		}
		if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
			return err
		}
		version = 2
	}
	if version < 3 {
		// dismissed records a manual removal. selected=0 alone also means
		// "never chosen", so a later auto-select of the same message must
		// consult this flag instead of putting the post back.
		if err := addVacancyColumn(db, "dismissed", `INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
			return err
		}
	}
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_vacancies_selected_date ON vacancies(selected, message_unix DESC)`)
	return err
}

func addVacancyColumn(db *sql.DB, name, decl string) error {
	_, err := db.Exec(`ALTER TABLE vacancies ADD COLUMN ` + name + ` ` + decl)
	if err == nil || strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return nil
	}
	return err
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// InsertVacancy hard-dedups on message_id and soft-dedups on content hash.
// A repeated message id only refreshes last_seen. AutoSelect is not applied
// again: a dismissed row stays out of the selected view. A new id with a
// known hash is stored with duplicate_of set and status archived.
func (s *Store) InsertVacancy(ctx context.Context, in Incoming) (Outcome, error) {
	if in.MessageID <= 0 {
		return Outcome{}, fmt.Errorf("message_id must be positive")
	}
	if strings.TrimSpace(in.Text) == "" || contenthash.Empty(in.Text) {
		return Outcome{}, fmt.Errorf("empty vacancy text")
	}
	hash := contenthash.Hash(in.Text)
	roles, err := json.Marshal(in.MatchedRoles)
	if err != nil {
		return Outcome{}, err
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Outcome{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := scanVacancy(tx.QueryRowContext(ctx,
		`SELECT `+vacancyCols+` FROM vacancies WHERE message_id = ?`, in.MessageID))
	if err == nil {
		// Do not apply AutoSelect. If the user removed the post, force it to
		// stay unselected even when this sighting is a role match.
		if _, err := tx.ExecContext(ctx, `
UPDATE vacancies
SET last_seen_unix = ?,
    selected = CASE WHEN dismissed = 1 THEN 0 ELSE selected END
WHERE id = ?`, nowUnix, existing.ID); err != nil {
			return Outcome{}, err
		}
		row, err := scanVacancy(tx.QueryRowContext(ctx,
			`SELECT `+vacancyCols+` FROM vacancies WHERE id = ?`, existing.ID))
		if err != nil {
			return Outcome{}, err
		}
		if err := tx.Commit(); err != nil {
			return Outcome{}, err
		}
		return Outcome{Vacancy: row, HardDuplicate: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Outcome{}, err
	}

	var canonical sql.NullInt64
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM vacancies WHERE content_hash = ? ORDER BY id ASC LIMIT 1`, hash).Scan(&canonical)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Outcome{}, err
	}
	status := StatusNew
	var dup any
	soft := false
	selected := 0
	source := ""
	if canonical.Valid {
		status = StatusArchived
		dup = canonical.Int64
		soft = true
	} else if in.AutoSelect {
		selected = 1
		source = SelectionAuto
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO vacancies (
  message_id, chat_id, content_hash, text, link, message_unix, matched_roles,
  status, first_seen_unix, last_seen_unix, duplicate_of, selected, selection_source, dismissed
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.MessageID, in.ChatID, hash, in.Text, in.Link, in.MessageUnix, string(roles),
		status, nowUnix, nowUnix, dup, selected, source, 0)
	if err != nil {
		return Outcome{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Outcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return Outcome{}, err
	}
	row, err := s.Get(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Vacancy: row, Created: true, SoftDuplicate: soft}, nil
}

// Get loads one vacancy by its database id.
func (s *Store) Get(ctx context.Context, id int64) (Vacancy, error) {
	row, err := scanVacancy(s.db.QueryRowContext(ctx, `SELECT `+vacancyCols+` FROM vacancies WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Vacancy{}, ErrNotFound
	}
	return row, err
}

// ErrNotFound is returned when a vacancy id does not exist.
var ErrNotFound = errors.New("вакансия не найдена")

// List returns vacancies newest first. ViewSelected keeps automatic and manual
// picks. ViewAll returns every stored #вакансия post.
func (s *Store) List(ctx context.Context, view string, limit, offset int) ([]Vacancy, error) {
	if view != ViewSelected && view != ViewAll {
		return nil, fmt.Errorf("неизвестный вид %q", view)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	q := `SELECT ` + vacancyCols + ` FROM vacancies`
	args := []any{}
	if view == ViewSelected {
		q += ` WHERE selected = 1`
	}
	q += ` ORDER BY message_unix DESC, message_id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Vacancy
	for rows.Next() {
		item, err := scanVacancy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if out == nil {
		out = []Vacancy{}
	}
	return out, rows.Err()
}

// MarkRead moves a new vacancy to read. Archived duplicates stay archived.
func (s *Store) MarkRead(ctx context.Context, id int64) (Vacancy, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE vacancies SET status = ? WHERE id = ? AND status = ?`, StatusRead, id, StatusNew)
	if err != nil {
		return Vacancy{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Vacancy{}, err
	}
	if n == 0 {
		if _, err := s.Get(ctx, id); err != nil {
			return Vacancy{}, err
		}
	}
	return s.Get(ctx, id)
}

// Select adds a saved post to the selected view and clears a previous removal.
// A post that is already selected (automatically or by hand) is returned unchanged.
func (s *Store) Select(ctx context.Context, id int64) (Vacancy, error) {
	res, err := s.db.ExecContext(ctx, `
UPDATE vacancies
SET selected = 1, selection_source = ?, dismissed = 0
WHERE id = ? AND selected = 0`, SelectionManual, id)
	if err != nil {
		return Vacancy{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Vacancy{}, err
	}
	row, err := s.Get(ctx, id)
	if err != nil {
		return Vacancy{}, err
	}
	if n == 0 && !row.Selected {
		return Vacancy{}, ErrNotFound
	}
	return row, nil
}

// Unselect removes a post from the selected view without deleting it.
// dismissed stays set so the next search cannot auto-select that message again.
// Select clears the veto. A post that is already out of the view is unchanged.
func (s *Store) Unselect(ctx context.Context, id int64) (Vacancy, error) {
	if _, err := s.db.ExecContext(ctx, `
UPDATE vacancies
SET selected = 0, dismissed = 1, selection_source = ''
WHERE id = ? AND selected = 1`, id); err != nil {
		return Vacancy{}, err
	}
	return s.Get(ctx, id)
}

// Counts returns row counts by status.
func (s *Store) Counts(ctx context.Context) (Counts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM vacancies GROUP BY status`)
	if err != nil {
		return Counts{}, err
	}
	defer rows.Close()
	var c Counts
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return Counts{}, err
		}
		switch status {
		case StatusNew:
			c.New = n
		case StatusRead:
			c.Read = n
		case StatusArchived:
			c.Archived = n
		}
		c.Total += n
	}
	if err := rows.Err(); err != nil {
		return Counts{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM vacancies WHERE selected = 1`).Scan(&c.Selected); err != nil {
		return Counts{}, err
	}
	return c, nil
}

// StartRun opens a run row and marks any leftover running row as failed.
func (s *Store) StartRun(ctx context.Context, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE runs SET status = 'fail', finished_unix = ?, error = 'прервано' WHERE status = 'running'`,
		now.Unix()); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO runs (started_unix, status, found, added) VALUES (?, 'running', 0, 0)`, now.Unix())
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// FinishRun closes a run row.
func (s *Store) FinishRun(ctx context.Context, id int64, now time.Time, status string, found, added int, errText string) (Run, error) {
	if status != "ok" && status != "fail" {
		return Run{}, fmt.Errorf("run status %q", status)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE runs SET finished_unix = ?, status = ?, found = ?, added = ?, error = ? WHERE id = ?`,
		now.Unix(), status, found, added, errText, id); err != nil {
		return Run{}, err
	}
	return s.runByID(ctx, id)
}

// LastRun returns the newest run, or false when none exist.
func (s *Store) LastRun(ctx context.Context) (Run, bool, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, started_unix, finished_unix, status, found, added, error
FROM runs ORDER BY id DESC LIMIT 1`)
	run, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, err
	}
	return run, true, nil
}

func (s *Store) runByID(ctx context.Context, id int64) (Run, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, started_unix, finished_unix, status, found, added, error
FROM runs WHERE id = ?`, id)
	return scanRun(row)
}

// LoadCursor reads the search checkpoint.
func (s *Store) LoadCursor(ctx context.Context) (cursor.State, error) {
	var st cursor.State
	var err error
	if st.MessageID, err = s.metaInt(ctx, "checkpoint_message_id"); err != nil {
		return st, err
	}
	if st.MessageUnix, err = s.metaInt(ctx, "checkpoint_message_unix"); err != nil {
		return st, err
	}
	if st.BackfillBefore, err = s.metaInt(ctx, "backfill_before_id"); err != nil {
		return st, err
	}
	if st.SeenHighID, err = s.metaInt(ctx, "seen_high_id"); err != nil {
		return st, err
	}
	if st.SeenHighUnix, err = s.metaInt(ctx, "seen_high_unix"); err != nil {
		return st, err
	}
	if st.MinUnix, err = s.metaInt(ctx, "backfill_min_unix"); err != nil {
		return st, err
	}
	return st, nil
}

// SaveCursor writes the checkpoint keys in one transaction.
func (s *Store) SaveCursor(ctx context.Context, st cursor.State) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	pairs := []struct {
		k string
		v int64
	}{
		{"checkpoint_message_id", st.MessageID},
		{"checkpoint_message_unix", st.MessageUnix},
		{"backfill_before_id", st.BackfillBefore},
		{"seen_high_id", st.SeenHighID},
		{"seen_high_unix", st.SeenHighUnix},
		{"backfill_min_unix", st.MinUnix},
	}
	for _, pair := range pairs {
		if err := putMeta(ctx, tx, pair.k, strconv.FormatInt(pair.v, 10)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Meta reads one meta value.
func (s *Store) Meta(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetMeta upserts one meta value.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	return putMeta(ctx, s.db, key, value)
}

func (s *Store) metaInt(ctx context.Context, key string) (int64, error) {
	raw, ok, err := s.Meta(ctx, key)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return 0, err
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("meta %s: %w", key, err)
	}
	return v, nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func putMeta(ctx context.Context, ex execer, key, value string) error {
	_, err := ex.ExecContext(ctx, `
INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanVacancy(row scanner) (Vacancy, error) {
	var v Vacancy
	var roles string
	var dup sql.NullInt64
	var selected int
	var dismissed int
	err := row.Scan(
		&v.ID, &v.MessageID, &v.ChatID, &v.ContentHash, &v.Text, &v.Link, &v.MessageUnix,
		&roles, &v.Status, &v.FirstSeenUnix, &v.LastSeenUnix, &dup, &selected, &v.SelectionSource, &dismissed,
	)
	if err != nil {
		return Vacancy{}, err
	}
	v.Selected = selected != 0
	v.Dismissed = dismissed != 0
	if err := json.Unmarshal([]byte(roles), &v.MatchedRoles); err != nil {
		return Vacancy{}, fmt.Errorf("matched_roles: %w", err)
	}
	if v.MatchedRoles == nil {
		v.MatchedRoles = []string{}
	}
	if dup.Valid {
		id := dup.Int64
		v.DuplicateOf = &id
	}
	return v, nil
}

func scanRun(row scanner) (Run, error) {
	var run Run
	var finished sql.NullInt64
	var errText sql.NullString
	err := row.Scan(&run.ID, &run.StartedUnix, &finished, &run.Status, &run.Found, &run.Added, &errText)
	if err != nil {
		return Run{}, err
	}
	if finished.Valid {
		v := finished.Int64
		run.FinishedUnix = &v
	}
	if errText.Valid {
		run.Error = errText.String
	}
	return run, nil
}
