// Package httpserver serves the local JSON API and the embedded PWA.
package httpserver

import (
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/isbur/bedolaga-vacancy-bot/internal/app"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
	"github.com/isbur/bedolaga-vacancy-bot/internal/telegram"
)

func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	_ = mime.AddExtensionType(".js", "text/javascript")
}

// New routes the API and the static shell. assets is the web root (index.html at /).
func New(svc *app.Service, assets fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/vacancies", func(w http.ResponseWriter, r *http.Request) {
		view := r.URL.Query().Get("view")
		if view == "" {
			view = store.ViewSelected
		}
		if view != store.ViewSelected && view != store.ViewAll {
			writeErr(w, http.StatusBadRequest, "view должен быть selected или all")
			return
		}
		limit := queryInt(r, "limit", 50)
		if limit > 200 {
			limit = 200
		}
		offset := queryInt(r, "offset", 0)
		rows, err := svc.Store.List(r.Context(), view, limit, offset)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		out := make([]app.VacancyJSON, 0, len(rows))
		for _, row := range rows {
			out = append(out, svc.Present(row))
		}
		writeJSON(w, http.StatusOK, map[string]any{"vacancies": out})
	})
	mux.HandleFunc("GET /api/vacancies/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		row, err := svc.Store.Get(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "вакансия не найдена")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		writeJSON(w, http.StatusOK, svc.Present(row))
	})
	mux.HandleFunc("POST /api/vacancies/{id}/read", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		row, err := svc.Store.MarkRead(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "вакансия не найдена")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		writeJSON(w, http.StatusOK, svc.Present(row))
	})
	mux.HandleFunc("POST /api/vacancies/{id}/select", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		row, err := svc.Store.Select(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "вакансия не найдена")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		writeJSON(w, http.StatusOK, svc.Present(row))
	})
	mux.HandleFunc("POST /api/vacancies/{id}/unselect", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		row, err := svc.Store.Unselect(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "вакансия не найдена")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		writeJSON(w, http.StatusOK, svc.Present(row))
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		view, err := svc.Snapshot(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, app.PublicError(err))
			return
		}
		writeJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("POST /api/search", func(w http.ResponseWriter, r *http.Request) {
		run, err := svc.SearchNow(r.Context())
		if errors.Is(err, app.ErrBusy) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, telegram.ErrUnauthorized) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": app.PublicError(err),
				"run":   svc.PresentRun(run),
			})
			return
		}
		if err != nil {
			code := http.StatusInternalServerError
			body := map[string]any{"error": app.PublicError(err)}
			if run.ID != 0 {
				body["run"] = svc.PresentRun(run)
			}
			writeJSON(w, code, body)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"run": svc.PresentRun(run)})
	})
	fileServer := http.FileServer(http.FS(assets))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "не найдено")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'")
		fileServer.ServeHTTP(w, r)
	}))
	return mux
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "некорректный id")
		return 0, false
	}
	return id, true
}

func queryInt(r *http.Request, key string, fallback int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func writeErr(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
