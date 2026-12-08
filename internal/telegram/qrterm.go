package telegram

import (
	"image"
	"image/color"
	"io"
)

// writeQR draws a QR image with half-block characters. The login URL is not printed.
func writeQR(w io.Writer, img image.Image) error {
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 2 {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			top := dark(img.At(x, y))
			bot := y+1 < bounds.Max.Y && dark(img.At(x, y+1))
			if _, err := io.WriteString(w, qrGlyph(top, bot)); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(w, "\n"); err != nil {
			return err
		}
	}
	return nil
}

func qrGlyph(top, bot bool) string {
	switch {
	case top && bot:
		return "█"
	case top:
		return "▀"
	case bot:
		return "▄"
	default:
		return " "
	}
}

func dark(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return int(r)+int(g)+int(b) < 0x18000
}
