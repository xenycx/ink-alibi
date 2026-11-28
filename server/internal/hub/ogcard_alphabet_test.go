package hub

import (
	"testing"

	"inkalibi/internal/ogcard"
)

// The share card has a tile for every letter a room code can contain.
func TestShareCardAlphabetMatchesRoomCodes(t *testing.T) {
	if ogcard.Alphabet != codeAlphabet || ogcard.CodeLen != codeLen {
		t.Fatalf("ogcard %q/%d, hub %q/%d", ogcard.Alphabet, ogcard.CodeLen, codeAlphabet, codeLen)
	}
}
