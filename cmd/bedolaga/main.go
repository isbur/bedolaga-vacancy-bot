// Command bedolaga is a Termux-oriented vacancy monitor: gotd search, SQLite, and a local PWA.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/isbur/bedolaga-vacancy-bot/internal/app"
	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
	"github.com/isbur/bedolaga-vacancy-bot/internal/httpserver"
	"github.com/isbur/bedolaga-vacancy-bot/internal/monitor"
	"github.com/isbur/bedolaga-vacancy-bot/internal/store"
	"github.com/isbur/bedolaga-vacancy-bot/internal/telegram"
	"github.com/isbur/bedolaga-vacancy-bot/internal/web"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fsFlags := flag.NewFlagSet("bedolaga", flag.ContinueOnError)
	fsFlags.SetOutput(os.Stderr)
	configPath := fsFlags.String("config", "config.json", "путь к JSON-конфигу")
	qrTimeout := fsFlags.Duration("qr-timeout", 3*time.Minute, "сколько ждать QR или код из Telegram (от 30s)")
	qrTerminal := fsFlags.Bool("qr-terminal", false, "рисовать QR символами в терминале (в Termux обычно ломается)")
	fsFlags.Usage = func() {
		fmt.Fprintf(os.Stderr, `bedolaga — локальный монитор вакансий для Termux (gotd, SQLite, PWA).

Использование:
  bedolaga -config config.json login
  bedolaga -config config.json login --phone +79990000000
  bedolaga -config config.json search
  bedolaga -config config.json serve
  bedolaga -config config.json status

Команды ничего не отправляют в Telegram. Сессия Telethon не подходит.
login без --phone в терминале спрашивает номер; пустая строка оставляет вход по QR.
`)
		fsFlags.PrintDefaults()
	}
	if err := fsFlags.Parse(args); err != nil {
		return 2
	}
	if fsFlags.NArg() < 1 {
		fsFlags.Usage()
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
		return 2
	}
	command := fsFlags.Arg(0)
	rest := fsFlags.Args()[1:]
	var loginPhone string
	if command == "login" {
		phone, err := parseLoginFlags(rest)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 2
		}
		loginPhone = phone
	} else if len(rest) != 0 {
		fsFlags.Usage()
		return 2
	}
	if command == "login" || command == "search" || command == "serve" {
		if err := cfg.RequireAPI(); err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 2
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch command {
	case "login":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		defer st.Close()
		if err := telegram.Login(ctx, cfg, telegram.LoginOptions{Timeout: *qrTimeout, TerminalQR: *qrTerminal, Phone: loginPhone}); err != nil {
			return fail(err)
		}
		if err := st.SetMeta(ctx, "session_ok", "1"); err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		return 0
	case "search":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		defer st.Close()
		svc := newService(cfg, st)
		if _, err := svc.SearchNow(ctx); err != nil {
			return fail(err)
		}
		return 0
	case "serve":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		defer st.Close()
		svc := newService(cfg, st)
		return serve(ctx, cfg, svc)
	case "status":
		st, err := store.Open(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		defer st.Close()
		view, err := newService(cfg, st).Snapshot(ctx)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(view); err != nil {
			fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
			return 1
		}
		return 0
	default:
		fsFlags.Usage()
		return 2
	}
}

func parseLoginFlags(args []string) (string, error) {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	phone := fs.String("phone", "", "номер в формате +79990000000; без флага в терминале номер спросят")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "login [--phone +79990000000]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 0 {
		return "", fmt.Errorf("лишние аргументы у login")
	}
	return strings.TrimSpace(*phone), nil
}

func newService(cfg config.Config, st *store.Store) *app.Service {
	return &app.Service{
		Cfg:   cfg,
		Store: st,
		Run: func(ctx context.Context) (monitor.Result, error) {
			return telegram.RunSearch(ctx, cfg, st)
		},
	}
}

func serve(ctx context.Context, cfg config.Config, svc *app.Service) int {
	assets, err := fs.Sub(web.Static, "static")
	if err != nil {
		fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
		return 1
	}
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpserver.New(svc, assets),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       time.Minute,
	}
	go svc.RunDaily(ctx)
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shut)
	}()
	log.Printf("http://%s  ежедневно в %02d:%02d %s", cfg.HTTPAddr, cfg.Schedule.Hour, cfg.Schedule.Minute, cfg.Timezone)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return 0
	}
	fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
	return 1
}

func fail(err error) int {
	fmt.Fprintf(os.Stderr, "bedolaga: %s\n", err)
	if errors.Is(err, telegram.ErrUnauthorized) {
		return 2
	}
	return 1
}
