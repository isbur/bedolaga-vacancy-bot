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

// LoginOptions controls QR login presentation.
type LoginOptions struct {
	// Timeout is how long to wait for the scan. Values under 30s are raised to 30s.
	Timeout time.Duration
	// TerminalQR draws the half-block QR even on a narrow Termux screen.
	TerminalQR bool
}

// Login waits until Telegram accepts a QR login.
// Every token refresh prints the tg:// URL from qrlogin.Token.URL and rewrites
// qr-login.png next to the session file. A Telethon session cannot be reused.
func Login(ctx context.Context, cfg config.Config, opts LoginOptions) error {
	qrTimeout := opts.Timeout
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
		pngPath, err := qrPNGPath(cfg.SessionPath)
		if err != nil {
			return err
		}
		isTTY, width := stdoutSize()
		fmt.Fprintln(os.Stdout, "Сессия Telethon не подходит. Ниже будет ссылка tg://login?token=… и файл QR.")
		fmt.Fprintln(os.Stdout, "На этом же телефоне откройте ссылку (в Termux её попробует открыть termux-open) или картинку QR.")
		fmt.Fprintln(os.Stdout, "Не пересылайте ссылку. Символьный QR в терминале по умолчанию выключен: в Termux он растягивается. Флаг -qr-terminal включает его.")
		view := loginPresenter{
			out:           os.Stdout,
			pngPath:       pngPath,
			forceTerminal: opts.TerminalQR,
			isTTY:         isTTY,
			termWidth:     width,
		}
		shown := 0
		_, err = flow.Auth(loginCtx, loggedIn, func(_ context.Context, token qrlogin.Token) error {
			shown++
			img, imgErr := token.Image(qr.M)
			if imgErr != nil {
				return imgErr
			}
			// Token.URL is tg://login?token=<base64url> from gotd qrlogin.
			return view.show(token.URL(), img, shown > 1)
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

func stdoutSize() (isTTY bool, width int) {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return false, 0
	}
	width, _, err := term.GetSize(fd)
	if err != nil {
		return true, 0
	}
	return true, width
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
