// Package filter is the local role check applied after Telegram's #вакансия search.
// Patterns match vacancy_digest/filters.py. Lookbehind is required, so this
// uses regexp2 rather than RE2.
package filter

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// DefaultRolePatterns is role wording, not a list of tools.
// Docker/Kubernetes/CI are intentionally absent.
var DefaultRolePatterns = []string{
	`\bdev[\s\-]?ops\b`,
	`\bdevsecops\b`,
	`\bsre\b`,
	`\bsite\s+reliability\b`,
	`\breliability\s+engineers?\b`,
	`\bsys[\s\-]?admin\b`,
	`\bsystem[s]?\s+admin(?:istrator)?s?\b`,
	`\blinux\s+admin(?:istrator)?s?\b`,
	`\bunix\s+admin(?:istrator)?s?\b`,
	`\bplatform\s+engineers?\b`,
	`\bplatform\s+engineering\b`,
	`\binfrastructure\s+engineers?\b`,
	`\binfrastructure\s+engineering\b`,
	`(?<![\w])системн\w*\s+администратор\w*`,
	`(?<![\w])сисадмин\w*`,
	`(?<![\w])инфраструктур\w*`,
	`(?<![\w])linux[-\s]?админ\w*`,
	`(?<![\w])линукс[-\s]?админ\w*`,
	`(?<![\w])администратор\w*\s+(?:linux|линукс|unix|юникс|сервер\w*)`,
	`(?<![\w])инженер\w*\s+(?:по\s+)?инфраструктур\w*`,
	`(?<![\w])инженер\w*\s+(?:devops|sre)\b`,
}

// Filters is a compiled hashtag-plus-role matcher.
type Filters struct {
	hashtags *regexp2.Regexp
	roles    []*regexp2.Regexp
	exclude  []*regexp2.Regexp
}

// Match is the local decision for one message body.
type Match struct {
	Hashtags []string
	Roles    []string
}

// OK is true when a hashtag and at least one role were found and no exclude hit.
func (m Match) OK() bool {
	return len(m.Hashtags) > 0 && len(m.Roles) > 0
}

// Compile builds filters. A nil roles slice selects DefaultRolePatterns.
// A non-nil slice replaces them, including an empty list (then nothing matches).
func Compile(hashtags []string, roles *[]string, extra, exclude []string) (*Filters, error) {
	tags, err := cleanHashtags(hashtags)
	if err != nil {
		return nil, err
	}
	selected := DefaultRolePatterns
	if roles != nil {
		selected = *roles
	}
	compiledRoles := make([]*regexp2.Regexp, 0, len(selected)+len(extra))
	for _, item := range selected {
		re, err := compileUser(item, "role")
		if err != nil {
			return nil, err
		}
		compiledRoles = append(compiledRoles, re)
	}
	for _, item := range extra {
		re, err := compileUser(item, "role")
		if err != nil {
			return nil, err
		}
		compiledRoles = append(compiledRoles, re)
	}
	compiledExclude := make([]*regexp2.Regexp, 0, len(exclude))
	for _, item := range exclude {
		re, err := compileUser(item, "exclude")
		if err != nil {
			return nil, err
		}
		compiledExclude = append(compiledExclude, re)
	}
	tagRE, err := compileOne(`(?<![\w])#(?:` + strings.Join(escapeAll(tags), "|") + `)(?![\w])`)
	if err != nil {
		return nil, fmt.Errorf("hashtag pattern: %w", err)
	}
	return &Filters{hashtags: tagRE, roles: compiledRoles, exclude: compiledExclude}, nil
}

// MatchText applies the hashtag, exclude, and role rules. Empty text does not match.
func (f *Filters) MatchText(text string) (Match, error) {
	if strings.TrimSpace(text) == "" {
		return Match{}, nil
	}
	foundTags, err := findAll(f.hashtags, text)
	if err != nil {
		return Match{}, err
	}
	foundTags = unique(foundTags)
	if len(foundTags) == 0 {
		return Match{}, nil
	}
	for _, pattern := range f.exclude {
		ok, err := pattern.MatchString(text)
		if err != nil {
			return Match{}, err
		}
		if ok {
			return Match{Hashtags: foundTags}, nil
		}
	}
	var roles []string
	for _, pattern := range f.roles {
		m, err := pattern.FindStringMatch(text)
		if err != nil {
			return Match{}, err
		}
		if m == nil {
			continue
		}
		roles = append(roles, clip(m.String(), 120))
	}
	return Match{Hashtags: foundTags, Roles: roles}, nil
}

func cleanHashtags(hashtags []string) ([]string, error) {
	cleaned := make([]string, 0, len(hashtags))
	seen := map[string]struct{}{}
	for _, tag := range hashtags {
		normalized := strings.ToLower(strings.TrimSpace(strings.TrimLeft(tag, "#")))
		if normalized == "" || strings.ContainsAny(normalized, " \t\r\n") {
			return nil, fmt.Errorf("hashtag must be a single token")
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		cleaned = append(cleaned, normalized)
	}
	if len(cleaned) == 0 {
		return nil, fmt.Errorf("at least one hashtag is required")
	}
	sort.SliceStable(cleaned, func(i, j int) bool {
		return utf8.RuneCountInString(cleaned[i]) > utf8.RuneCountInString(cleaned[j])
	})
	return cleaned, nil
}

func escapeAll(tags []string) []string {
	out := make([]string, len(tags))
	for i, tag := range tags {
		out[i] = regexp2.Escape(tag)
	}
	return out
}

func compileUser(pattern, kind string) (*regexp2.Regexp, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("empty %s pattern", kind)
	}
	re, err := compileOne(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid %s pattern: %w", kind, err)
	}
	return re, nil
}

func compileOne(pattern string) (*regexp2.Regexp, error) {
	re, err := regexp2.Compile(pattern, regexp2.IgnoreCase)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = 200 * time.Millisecond
	return re, nil
}

func findAll(re *regexp2.Regexp, text string) ([]string, error) {
	var out []string
	m, err := re.FindStringMatch(text)
	for m != nil && err == nil {
		out = append(out, m.String())
		m, err = re.FindNextMatch(m)
	}
	return out, err
}

func unique(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
