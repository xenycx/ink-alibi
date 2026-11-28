package hub

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNameRunes   = 16
	maxChatRunes   = 200
	maxNoticeRunes = 200
	maxCustom      = 500
	maxCustomRunes = 80
	maxThemeRunes  = 60
)

// cleanName normalises a display name: invalid UTF-8, control and format
// characters are removed, whitespace runs collapse to one space, and the
// result is trimmed. Valid names have 1..16 runes.
func cleanName(s string) (string, bool) {
	if len(s) > 1024 {
		return "", false
	}
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = true
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == utf8.RuneError:
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	out := b.String()
	n := utf8.RuneCountInString(out)
	if n < 1 || n > maxNameRunes {
		return "", false
	}
	return out, true
}

// nameKey is the case-insensitive identity of a cleaned name.
func nameKey(s string) string { return strings.ToLower(s) }

// cleanText prepares free text (chat, admin notices): invalid UTF-8 and
// control characters are removed (line breaks and tabs become spaces) and
// the result is trimmed. Valid texts have 1..max runes.
func cleanText(s string, max int) (string, bool) {
	if len(s) > max*8 {
		return "", false
	}
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r), r == utf8.RuneError:
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if n < 1 || n > max {
		return "", false
	}
	return s, true
}

var errSettingsLimits = errors.New("settings exceed limits")

// checkSettingsLimits enforces the limits that must be rejected rather than
// clamped: at most 500 custom prompts of at most 80 runes each (after
// trimming) and an AI theme of at most 60 runes.
func checkSettingsLimits(custom []string, theme string) error {
	if len(custom) > maxCustom {
		return errSettingsLimits
	}
	for _, c := range custom {
		if utf8.RuneCountInString(strings.TrimSpace(c)) > maxCustomRunes {
			return errSettingsLimits
		}
	}
	if utf8.RuneCountInString(strings.TrimSpace(theme)) > maxThemeRunes {
		return errSettingsLimits
	}
	return nil
}
