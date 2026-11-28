package proto

import (
	"strings"
	"testing"
)

func TestFlexIDAndAIMessages(t *testing.T) {
	for in, want := range map[string]string{`{"t":"translate","id":12}`: "12", `{"t":"kick","id":"p3"}`: "p3", `{"t":"x"}`: ""} {
		m, err := ParseClient([]byte(in))
		if err != nil || string(m.ID) != want {
			t.Errorf("%s: id %q err %v", in, m.ID, err)
		}
	}
	for _, in := range []string{`{"t":"translate","id":1.5}`, `{"t":"translate","id":true}`} {
		if _, err := ParseClient([]byte(in)); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
	m, err := ParseClient([]byte(`{"t":"aiwords","action":"suggest","words":["a","b"],"lang":"ka"}`))
	if err != nil || m.Action != AIWordsSuggest || len(m.Words) != 2 || m.Lang != "ka" {
		t.Fatalf("aiwords %+v %v", m, err)
	}
	if s := string(AIWordsMsg("suggest", "en", nil)); s != `{"t":"aiwords","action":"suggest","lang":"en","words":[]}` {
		t.Fatal(s)
	}
	if s := string(TranslationMsg(7, "ka", "გამარჯობა")); !strings.Contains(s, `"t":"translation","id":7,"lang":"ka","text":"გამარჯობა"`) {
		t.Fatal(s)
	}
}
