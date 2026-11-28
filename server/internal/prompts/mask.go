package prompts

import (
	"strings"
	"unicode"
)

// Hint levels accepted by Mask.
const (
	HintLetters  = "letters"
	HintLengths  = "lengths"
	HintCategory = "category"
)

// isApostrophe reports runes that join letters inside one word ("cat's").
func isApostrophe(r rune) bool {
	return r == '\'' || r == '’' || r == 'ʼ' || r == '‘'
}

// Mask turns a prompt into an impostor hint.
//
// Letters are Unicode letters (unicode.IsLetter), so Georgian (Mkhedruli),
// Cyrillic, accented Latin etc. all work. Every non-letter rune (spaces,
// digits, punctuation, hyphens) is copied verbatim, so the spacing of the
// output is exactly that of the prompt.
//
// Word rule: a word starts at a letter that follows the start of the string
// or any non-letter EXCEPT an apostrophe that itself follows a letter.
// So "well-known" is two words ("w___-k____") while "cat's" stays one word
// ("c__'_"). Combining marks (unicode.IsMark) belong to the preceding letter:
// they are kept if that letter is kept and dropped if it is masked.
//
// Levels: "letters" keeps the first letter of each word and replaces every
// other letter with '_'; "lengths" replaces every letter with '_';
// "category" (and any unknown level) returns "".
func Mask(prompt string, level string) string {
	if level != HintLetters && level != HintLengths {
		return ""
	}
	var b strings.Builder
	b.Grow(len(prompt))
	inWord := false   // previous significant rune was part of a word
	keptPrev := false // last letter was kept verbatim (for combining marks)
	for _, r := range prompt {
		switch {
		case unicode.IsLetter(r):
			if !inWord && level == HintLetters {
				b.WriteRune(r)
				keptPrev = true
			} else {
				b.WriteByte('_')
				keptPrev = false
			}
			inWord = true
		case unicode.IsMark(r) && inWord:
			if keptPrev {
				b.WriteRune(r)
			}
		case isApostrophe(r) && inWord:
			b.WriteRune(r) // word continues
		default:
			b.WriteRune(r)
			inWord = false
			keptPrev = false
		}
	}
	return b.String()
}
