package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits of the host word helpers and the chat translation.
const (
	MaxHelperInput   = 100 // words sent by the host per request
	MaxSuggestions   = 20
	MaxHelperRunes   = 80 // one word / phrase (the custom word limit)
	maxHelperPhrase  = 4  // words in one suggested phrase
	MaxChatTextRunes = 200
	MaxTranslation   = 400
)

const suggestSystemPrompt = `You help the host of "Ink Alibi", a party drawing game, fill the room's list of secret words: every player draws the secret word, the impostors only get a hint and must bluff.

The user message has the language, the host's current list and whether phrases are allowed. Suggest up to the requested number of NEW entries that clearly fit the list: the same topic, style and difficulty. Every entry is concrete and easy to recognise in a quick doodle, in the requested language, lowercase unless the language requires otherwise, with no numbering, quotes, emoji or final punctuation. If "phrases" is false every entry is exactly ONE word with no spaces; otherwise an entry may be a short phrase of at most 4 words. Never repeat an entry of the list, nor another form, plural or spelling of it. No real or famous people, no brands, no fictional characters owned by companies.

Reply with ONE JSON object and nothing else, exactly in this shape:
{"words": ["...", "..."]}
` + sharedRules

const translateWordsSystemPrompt = `You translate the list of secret words of "Ink Alibi", a party drawing game, for the host. Players draw these words, so translate the meaning: use the everyday word a native speaker would use to name the same drawable thing, not a letter-by-letter transliteration.

Reply with ONE JSON object and nothing else, exactly in this shape:
{"words": ["...", "..."]}
with one translation for every entry of the list, in the same order. If "phrases" is false every translation is exactly ONE word with no spaces (pick the closest single word); otherwise a short phrase is fine. Lowercase unless the language requires otherwise, no numbering, quotes, emoji or final punctuation.
` + sharedRules

const translateTextSystemPrompt = `You translate one chat message of "Ink Alibi", a party drawing game, for a player who reads the other language. Translate the meaning naturally and keep the casual tone; keep player names, numbers and emoji unchanged; do not add explanations, quotes or notes. If the message is already in the target language, return it unchanged.

Reply with ONE JSON object and nothing else, exactly in this shape:
{"text": "..."}
` + sharedRules

// Suggest asks for up to n (≤ MaxSuggestions) new entries like the host's
// words (≤ MaxHelperInput are sent) in lang. phrases allows short phrases;
// without it every entry is one word. Entries that repeat a word of the list
// (case-insensitive) are dropped.
func (g *Generator) Suggest(ctx context.Context, lang string, words []string, phrases bool, n int) ([]string, error) {
	if err := g.ready(lang); err != nil {
		return nil, err
	}
	n = min(max(n, 1), MaxSuggestions)
	list, have := helperInput(words)
	user, err := json.Marshal(map[string]any{"language": lang + " (" + langName(lang) + ")", "phrases": phrases, "count": n, "list": list})
	if err != nil {
		return nil, fmt.Errorf("ai: encode suggest: %w", err)
	}
	var out []string
	err = g.complete(ctx, "suggest ("+lang+")", suggestSystemPrompt, string(user), outTokens(lang, 200+40*n), 1.0, func(content string) error {
		ws, err := ParseWordList(content, lang, phrases, have)
		if err != nil {
			return err
		}
		out = ws[:min(len(ws), n)]
		return nil
	})
	return out, err
}

// TranslateWords translates the host's list (≤ MaxHelperInput words) from
// one language into the other ("en" ↔ "ka"). The result keeps the order of
// the usable translations; invalid or duplicate ones are dropped.
func (g *Generator) TranslateWords(ctx context.Context, from, to string, words []string, phrases bool) ([]string, error) {
	if err := g.ready(to); err != nil {
		return nil, err
	}
	if from != "en" && from != "ka" || from == to {
		return nil, fmt.Errorf("ai: bad translation %s → %s", from, to)
	}
	list, _ := helperInput(words)
	if len(list) == 0 {
		return []string{}, nil
	}
	user, err := json.Marshal(map[string]any{
		"from": from + " (" + langName(from) + ")", "to": to + " (" + langName(to) + ")", "phrases": phrases, "list": list,
	})
	if err != nil {
		return nil, fmt.Errorf("ai: encode translate: %w", err)
	}
	var out []string
	err = g.complete(ctx, "translate words ("+from+"→"+to+")", translateWordsSystemPrompt, string(user), outTokens(to, 200+40*len(list)), 0.3, func(content string) error {
		ws, err := ParseWordList(content, to, phrases, nil)
		out = ws
		return err
	})
	return out, err
}

// Translate translates one chat message into to ("en" or "ka").
func (g *Generator) Translate(ctx context.Context, to, text string) (string, error) {
	if err := g.ready(to); err != nil {
		return "", err
	}
	msg := cleanSentence(text)
	if utf8.RuneCountInString(msg) > MaxChatTextRunes {
		msg = string([]rune(msg)[:MaxChatTextRunes])
	}
	if msg == "" {
		return "", errors.New("ai: empty message")
	}
	user, err := json.Marshal(map[string]string{"to": to + " (" + langName(to) + ")", "message": msg})
	if err != nil {
		return "", fmt.Errorf("ai: encode translate: %w", err)
	}
	var out string
	err = g.complete(ctx, "translate ("+to+")", translateTextSystemPrompt, string(user), outTokens(to, 400), 0.2, func(content string) error {
		t, err := ParseTranslation(content, to)
		out = t
		return err
	})
	return out, err
}

// helperInput cleans and dedupes the host's words for the user message and
// returns the case-folded set of them.
func helperInput(words []string) ([]string, map[string]bool) {
	have := map[string]bool{}
	var list []string
	for _, w := range words {
		d := dataText(w)
		k := strings.ToLower(d)
		if d == "" || have[k] {
			continue
		}
		have[k] = true
		if len(list) < MaxHelperInput {
			list = append(list, d)
		}
	}
	return list, have
}

// ParseWordList reads {"words": [...]} and keeps the valid entries: cleaned
// (see CleanHelperWord), deduplicated and not in exclude (case-folded keys).
func ParseWordList(content, lang string, phrases bool, exclude map[string]bool) ([]string, error) {
	s, err := jsonObject(content)
	if err != nil {
		return nil, err
	}
	var v struct {
		Words []json.RawMessage `json:"words"`
	}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil, fmt.Errorf("content JSON: %w", err)
	}
	if v.Words == nil {
		return nil, errors.New("content JSON has no words")
	}
	out := []string{}
	seen := map[string]bool{}
	for _, rm := range v.Words {
		var raw string
		if json.Unmarshal(rm, &raw) != nil {
			continue
		}
		w, ok := CleanHelperWord(raw, lang, phrases)
		k := strings.ToLower(w)
		if !ok || seen[k] || exclude[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
	}
	if len(out) == 0 {
		return nil, errors.New("no usable words in response")
	}
	return out, nil
}

// CleanHelperWord sanitises one suggested or translated entry: 1..80 runes,
// one word (or, with phrases, at most 4 words), no URL or mention, and in the
// script of lang (inScript).
func CleanHelperWord(s, lang string, phrases bool) (string, bool) {
	w := cleanRaw(s)
	n := utf8.RuneCountInString(w)
	words := len(strings.Fields(w))
	if n < 1 || n > MaxHelperRunes || words == 0 || (!phrases && words > 1) || words > maxHelperPhrase {
		return "", false
	}
	if !plainText(w, lang) || !inScript(w, lang) {
		return "", false
	}
	return w, true
}

// ParseTranslation reads {"text": "..."}: cleaned, 1..400 runes, mostly in
// the script of lang (names and loan words of the other script may stay).
func ParseTranslation(content, lang string) (string, error) {
	s, err := jsonObject(content)
	if err != nil {
		return "", err
	}
	var v struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return "", fmt.Errorf("content JSON: %w", err)
	}
	t := cleanSentence(v.Text)
	if n := utf8.RuneCountInString(t); n < 1 || n > MaxTranslation {
		return "", errors.New("translation has a bad length")
	}
	if !mostlyScript(t, lang) {
		return "", errors.New("translation is in the wrong language")
	}
	return t, nil
}

// mostlyScript reports whether at least half of the letters of s are in the
// script of lang (Georgian Mkhedruli for "ka", Latin otherwise).
func mostlyScript(s, lang string) bool {
	var letters, georgian, latin int
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		switch {
		case isGeorgian(r):
			georgian++
		case unicode.Is(unicode.Latin, r):
			latin++
		}
	}
	if lang == "ka" {
		return georgian > 0 && georgian*2 >= letters
	}
	return latin > 0 && latin*2 >= letters
}

// DetectLang guesses the language of a chat message from its letters: "ka"
// when Georgian letters outnumber Latin ones, "en" when there are Latin
// letters, "" when there are no letters of either script.
func DetectLang(s string) string {
	var georgian, latin int
	for _, r := range s {
		switch {
		case isGeorgian(r):
			georgian++
		case unicode.Is(unicode.Latin, r) && unicode.IsLetter(r):
			latin++
		}
	}
	switch {
	case georgian == 0 && latin == 0:
		return ""
	case georgian > latin:
		return "ka"
	}
	return "en"
}
