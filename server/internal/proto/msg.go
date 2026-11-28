// Package proto defines the wire format shared by the hub and the web client
// : JSON control messages and the binary stroke /
// LOG frame codec. It is intentionally free of dependencies on the game
// package so it can be tested and fuzzed on its own.
package proto

import (
	"encoding/json"
	"errors"
	"strconv"
)

// Client → server message types.
const (
	TypeHello     = "hello"
	TypeSettings  = "settings"
	TypeStart     = "start"
	TypeKick      = "kick"
	TypeVote      = "vote"
	TypeNight     = "night"
	TypeChat      = "chat"
	TypeAgain     = "again"
	TypeReplay    = "replay"
	TypeLeave     = "leave"
	TypePing      = "ping"
	TypeAvatar    = "avatar"
	TypeStamp     = "stamp"     // gameover: Best Sketch / Best Bluff
	TypeReact     = "react"     // voting/result: float a sticker over a board
	TypeGuess     = "guess"     // guess phase: the voted-out impostor's last guess (text)
	TypeAIWords   = "aiwords"   // host, lobby: AI word helpers (action suggest | translate)
	TypeTranslate = "translate" // translate a chat message (id)
)

// aiwords actions.
const (
	AIWordsSuggest   = "suggest"
	AIWordsTranslate = "translate"
)

// Stamp kinds.
const (
	StampSketch = "sketch"
	StampBluff  = "bluff"
)

// Hello actions.
const (
	ActionCreate  = "create"
	ActionJoin    = "join"
	ActionResume  = "resume"
	ActionObserve = "observe"
)

// Version is the protocol version carried in hello.v.
const Version = 1

// Error codes.
const (
	ErrNotAdmin         = "not_admin"
	ErrBanned           = "banned"
	ErrCreationClosed   = "creation_closed"
	ErrRoomLocked       = "room_locked"
	ErrMuted            = "muted"
	ErrAIUnavailable    = "ai_unavailable"
	ErrRoomNotFound     = "room_not_found"
	ErrRoomFull         = "room_full"
	ErrNameTaken        = "name_taken"
	ErrBadName          = "bad_name"
	ErrSessionExpired   = "session_expired"
	ErrNotHost          = "not_host"
	ErrBadPhase         = "bad_phase"
	ErrBadRequest       = "bad_request"
	ErrRateLimited      = "rate_limited"
	ErrTooManyRooms     = "too_many_rooms"
	ErrServerFull       = "server_full"
	ErrNotEnoughPlayers = "not_enough_players"
	ErrNotEnoughPrompts = "not_enough_prompts"
	ErrBadTarget        = "bad_target"
)

// Chat channels.
const (
	ChannelAll   = "all"
	ChannelImp   = "imp"
	ChannelGhost = "ghost"
)

// Bye reasons.
const (
	ByeRestart = "restart"
	ByeClosed  = "closed"
)

// ClientMsg is the union of every client → server JSON message. Only the
// fields relevant to T are meaningful. Settings is kept raw so the hub can
// decode it into game.Settings (keeps this package free of game).
type ClientMsg struct {
	T        string          `json:"t"`
	V        int             `json:"v,omitempty"`
	Action   string          `json:"action,omitempty"`
	Name     string          `json:"name,omitempty"`
	Code     string          `json:"code,omitempty"`
	Token    string          `json:"token,omitempty"`
	Lang     string          `json:"lang,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
	ID       FlexID          `json:"id,omitempty"` // kick: player id; translate: chat message id (number)
	Target   string          `json:"target,omitempty"`
	Text     string          `json:"text,omitempty"`
	Channel  string          `json:"channel,omitempty"`
	Round    int             `json:"round,omitempty"`
	Avatar   string          `json:"avatar,omitempty"`  // hello create/join
	Seed     string          `json:"seed,omitempty"`    // avatar message
	Profile  string          `json:"profile,omitempty"` // hello: economy credential "<id>.<key>"
	Kind     string          `json:"kind,omitempty"`    // stamp
	Sticker  string          `json:"sticker,omitempty"` // react
	Words    []string        `json:"words,omitempty"`   // aiwords
}

// FlexID is an id sent as a JSON string or as an integer (chat message ids
// are numbers); either way it is kept as its string form.
type FlexID string

// UnmarshalJSON accepts a string or an integer.
func (f *FlexID) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = FlexID(s)
		return nil
	}
	if string(b) == "null" {
		return nil
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return errors.New("proto: id is neither a string nor an integer")
	}
	*f = FlexID(strconv.FormatInt(n, 10))
	return nil
}

// ErrBadMessage is returned for text frames that are not a valid message.
var ErrBadMessage = errors.New("proto: bad message")

// ParseClient decodes a client text frame. It only checks that the payload is
// a JSON object with a non-empty "t"; per-type validation is the hub's job.
func ParseClient(data []byte) (ClientMsg, error) {
	var m ClientMsg
	if err := json.Unmarshal(data, &m); err != nil {
		return ClientMsg{}, ErrBadMessage
	}
	if m.T == "" {
		return ClientMsg{}, ErrBadMessage
	}
	return m, nil
}

// ---- server → client ----

// Welcome is sent after a successful hello.
type Welcome struct {
	T     string `json:"t"`
	You   string `json:"you"`
	Token string `json:"token"`
	Code  string `json:"code"`
	Slot  int    `json:"slot"`
}

// State carries the personalised room view. Room is a *game.RoomView.
type State struct {
	T    string `json:"t"`
	Now  int64  `json:"now"`
	Room any    `json:"room"`
}

// Chat is a delivered chat message.
type Chat struct {
	T       string `json:"t"`
	ID      int64  `json:"id"`
	From    string `json:"from"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	Channel string `json:"channel"`
	TS      int64  `json:"ts"`
}

// Error reports a failed request.
type Error struct {
	T    string `json:"t"`
	Code string `json:"code"`
	Msg  string `json:"msg,omitempty"`
}

// Bye announces that the server closes the socket.
type Bye struct {
	T      string `json:"t"`
	Reason string `json:"reason"`
}

// Announce carries the global admin banner ("" = cleared).
type Announce struct {
	T    string `json:"t"`
	Text string `json:"text"`
}

// Notice is a room-level informational message.
type Notice struct {
	T      string         `json:"t"`
	Key    string         `json:"key"`
	Params map[string]any `json:"params,omitempty"`
}

// Look carries the admin look. Look is a look.View.
type Look struct {
	T    string `json:"t"`
	Look any    `json:"look"`
}

// Reward carries one economy settlement for this player (economy.Summary).
type Reward struct {
	T      string `json:"t"`
	Reward any    `json:"reward"`
}

// React is a sticker floated over a player's board.
type React struct {
	T       string `json:"t"`
	From    string `json:"from"`
	Target  string `json:"target"`
	Sticker string `json:"sticker"`
}

// AIWords answers an aiwords request (to the requester only).
type AIWords struct {
	T      string   `json:"t"`
	Action string   `json:"action"`
	Lang   string   `json:"lang"` // language of words
	Words  []string `json:"words"`
}

// Translation answers a translate request (to the requester only).
type Translation struct {
	T    string `json:"t"`
	ID   int64  `json:"id"`
	Lang string `json:"lang"` // language of text
	Text string `json:"text"`
}

type bare struct {
	T string `json:"t"`
}

// Marshal encodes a server message. The message types above cannot fail to
// encode; a nil result is only possible for foreign values and callers treat
// it as "nothing to send".
func Marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// Pre-encoded constant messages.
var (
	PongMsg       = Marshal(bare{T: "pong"})
	KickedMsg     = Marshal(bare{T: "kicked"})
	ByeRestartMsg = Marshal(Bye{T: "bye", Reason: ByeRestart})
	ByeClosedMsg  = Marshal(Bye{T: "bye", Reason: ByeClosed})
)

// ErrorMsg encodes an error message.
func ErrorMsg(code string) []byte { return Marshal(Error{T: "error", Code: code}) }

// WelcomeMsg encodes a welcome message.
func WelcomeMsg(you, token, code string, slot int) []byte {
	return Marshal(Welcome{T: "welcome", You: you, Token: token, Code: code, Slot: slot})
}

// StateMsg encodes a state message.
func StateMsg(now int64, room any) []byte { return Marshal(State{T: "state", Now: now, Room: room}) }

// AnnounceMsg encodes an announce message.
func AnnounceMsg(text string) []byte { return Marshal(Announce{T: "announce", Text: text}) }

// LookMsg encodes a look message.
func LookMsg(look any) []byte { return Marshal(Look{T: "look", Look: look}) }

// RewardMsg encodes a reward message.
func RewardMsg(summary any) []byte { return Marshal(Reward{T: "reward", Reward: summary}) }

// ReactMsg encodes a react message.
func ReactMsg(from, target, sticker string) []byte {
	return Marshal(React{T: "react", From: from, Target: target, Sticker: sticker})
}

// NoticeMsg encodes a notice message.
func NoticeMsg(key string, params map[string]any) []byte {
	return Marshal(Notice{T: "notice", Key: key, Params: params})
}

// ChatMsg encodes a chat message.
func ChatMsg(id int64, from, name, text, channel string, ts int64) []byte {
	return Marshal(Chat{T: "chat", ID: id, From: from, Name: name, Text: text, Channel: channel, TS: ts})
}

// AIWordsMsg encodes an aiwords answer.
func AIWordsMsg(action, lang string, words []string) []byte {
	if words == nil {
		words = []string{}
	}
	return Marshal(AIWords{T: "aiwords", Action: action, Lang: lang, Words: words})
}

// TranslationMsg encodes a translation answer.
func TranslationMsg(id int64, lang, text string) []byte {
	return Marshal(Translation{T: "translation", ID: id, Lang: lang, Text: text})
}
