package telegram

import (
	"bytes"
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestWriteQRUsesBlocksAndHidesNothingButGlyphs(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.Black)
	img.Set(1, 0, color.White)
	img.Set(0, 1, color.Black)
	img.Set(1, 1, color.White)
	var buf bytes.Buffer
	if err := writeQR(&buf, img); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if strings.Contains(got, "tg://") || strings.Contains(got, "http") {
		t.Fatalf("qr renderer leaked a url: %q", got)
	}
	if !strings.Contains(got, "█") && !strings.Contains(got, "▀") && !strings.Contains(got, "▄") {
		t.Fatalf("no blocks: %q", got)
	}
}

func TestGlyphs(t *testing.T) {
	if qrGlyph(true, true) != "█" || qrGlyph(true, false) != "▀" || qrGlyph(false, true) != "▄" || qrGlyph(false, false) != " " {
		t.Fatal(qrGlyph(true, false))
	}
}
