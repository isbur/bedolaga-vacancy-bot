package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"golang.org/x/term"
	"rsc.io/qr"

	"github.com/isbur/bedolaga-vacancy-bot/internal/config"
)

// ErrUnauthorized means the gotd session is missing or not logged in.
var ErrUnauthorized = errors.New("сессия не авторизована, выполните login")

// Login shows a QR code and waits until Telegram accepts it.
// The tg:// URL is not printed. A Telethon session file cannot be reused.
func Login(ctx context.Context, cfg config.Config, qrTimeout time.Duration) error {
	if qrTimeout < 30*time.Second {
		qrTimeout = 30 * time.Second
	}
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	return withClient(ctx, cfg, dispatcher, func(ctx context.Context, api *tg.Client, client *telegram.Client) error {
		status, err := client.Auth().Status(ctx)
		if err != nil {
			return err
		}
		if status.Authorized {
			fmt.Fprintln(os.Stdout, "Сессия уже авторизована.")
			return nil
		}
		loginCtx, cancel := context.WithTimeout(ctx, qrTimeout)
		defer cancel()
		flow := qrlogin.NewQR(api, cfg.APIID, cfg.APIHash, qrlogin.Options{
			Migrate:  client.MigrateTo,
			Password: readPassword,
		})
		fmt.Fprintln(os.Stdout, "Откройте Telegram → Настройки → Устройства → Подключить устройство и отсканируйте QR.")
		fmt.Fprintln(os.Stdout, "Ссылка tg:// на экран не выводится. Сессия Telethon не подходит.")
		shown := 0
		_, err = flow.Auth(loginCtx, loggedIn, func(_ context.Context, token qrlogin.Token) error {
			shown++
			if shown > 1 {
				fmt.Fprintln(os.Stdout, "Код обновлён, отсканируйте новый QR.")
			}
			img, err := token.Image(qr.M)
			if err != nil {
				return err
			}
			return writeQR(os.Stdout, img)
		})
		if err != nil {
			if errors.Is(loginCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("время ожидания QR истекло (%s)", qrTimeout)
			}
			return err
		}
		fmt.Fprintln(os.Stdout, "Вход выполнен.")
		return nil
	})
}

func readPassword(context.Context) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", fmt.Errorf("для пароля двухэтапной проверки нужен терминал")
	}
	fmt.Fprintln(os.Stderr, "Включена двухэтапная проверка. Введите пароль:")
	pw, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(pw)) == "" {
		return "", fmt.Errorf("пустой пароль")
	}
	return string(pw), nil
}
