// Package contenthash builds a stable fingerprint of a vacancy text.
//
// Near-reposts that differ only by case, whitespace, punctuation, emoji,
// URLs, or @mentions share a hash. A changed sentence does not: this is
// normalized equality, not an edit-distance fuzzy match.
package contenthash

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	zeroWidth = regexp.MustCompile("[\u200b\u200c\u200d\u2060\ufeff]")
	urlRe     = regexp.MustCompile(`(?i)(?:https?://|t\.me/|www\.)\S+`)
	mentionRe = regexp.MustCompile(`(?i)@[a-z0-9_]{3,32}`)
)

// Normalize reduces text to a comparable form: NFKC, case fold, no URLs,
// no @mentions, no punctuation or emoji, collapsed whitespace.
func Normalize(text string) string {
	text = norm.NFKC.String(text)
	text = strings.ToLower(text)
	text = zeroWidth.ReplaceAllString(text, "")
	text = urlRe.ReplaceAllString(text, " ")
	text = mentionRe.ReplaceAllString(text, " ")

	var b strings.Builder
	b.Grow(len(text))
	space := true
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// Hash is the hex SHA-256 of the normalized text.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(Normalize(text)))
	return hex.EncodeToString(sum[:])
}

// Empty reports whether normalization leaves nothing to compare.
func Empty(text string) bool {
	return Normalize(text) == "" || !utf8.ValidString(text)
}
