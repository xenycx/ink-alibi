package hub

import (
	"encoding/binary"
	"sync/atomic"

	"inkalibi/internal/proto"
)

// Stroke log caps.
const (
	maxPointsPerAuthor = 20000
	maxFillsPerAuthor  = 40
	fillPointCost      = 64 // a FILL counts as this many points against maxPointsPerAuthor
	maxRoundLogBytes   = 4 << 20
	maxRoomLogBytes    = 8 << 20

	// logChunkSize is the allocation unit of a round log. Entries are stored
	// already encoded in the LOG entry layout (t u32, len u16, frame), packed
	// into fixed chunks: one small allocation per ~2000 frames instead of two
	// per frame, and no append-doubling slack, so the memory held matches the
	// byte caps above.
	logChunkSize = 32 << 10
)

type roundLog struct {
	round    int
	chunks   [][]byte // encoded entries; every chunk but the last is (nearly) full
	count    int
	bytes    int
	duration uint32
	full     bool   // per-round cap reached; later frames are not stored
	replay   []byte // cached LOG(kind=replay) for the current content; nil = stale
}

// strokeStore keeps the relay frames of every round of the current game so
// late joiners get a snapshot and replays work at gameover. Owned by the room
// goroutine.
type strokeStore struct {
	roundCap int
	totalCap int
	rounds   []*roundLog // ascending by round; dropped rounds are removed
	total    int

	// Optional hub-wide budget shared by every room's store: frames are
	// refused while budget would exceed budgetCap. nil = no global limit.
	budget    *atomic.Int64
	budgetCap int64
}

// account adds delta stored bytes to the room total and the global budget.
func (s *strokeStore) account(delta int) {
	s.total += delta
	if s.budget != nil {
		s.budget.Add(int64(delta))
	}
}

func newStrokeStore(roundCap, totalCap int) *strokeStore {
	return &strokeStore{roundCap: roundCap, totalCap: totalCap}
}

// reset forgets every round (new game / back to lobby).
func (s *strokeStore) reset() {
	s.account(-s.total)
	s.rounds = nil
}

// startRound begins an empty log for round, replacing any existing log of it.
func (s *strokeStore) startRound(round int) {
	for i, r := range s.rounds {
		if r.round == round {
			s.account(-r.bytes)
			s.rounds = append(s.rounds[:i], s.rounds[i+1:]...)
			break
		}
	}
	s.rounds = append(s.rounds, &roundLog{round: round})
}

func (s *strokeStore) get(round int) *roundLog {
	for _, r := range s.rounds {
		if r.round == round {
			return r
		}
	}
	return nil
}

func (s *strokeStore) current() *roundLog {
	if len(s.rounds) == 0 {
		return nil
	}
	return s.rounds[len(s.rounds)-1]
}

// add appends a relay frame to the current round. It reports whether the
// frame was stored. Older rounds are dropped first when the room cap is hit.
func (s *strokeStore) add(t uint32, frame []byte) bool {
	cur := s.current()
	if cur == nil || cur.full || len(frame) > 0xFFFF {
		return false
	}
	size := proto.LogEntrySize(len(frame))
	if cur.bytes+size > s.roundCap {
		cur.full = true
		return false
	}
	for s.total+size > s.totalCap && len(s.rounds) > 1 {
		old := s.rounds[0]
		s.account(-old.bytes)
		s.rounds[0] = nil
		s.rounds = s.rounds[1:]
	}
	if s.total+size > s.totalCap {
		return false
	}
	if s.budget != nil && s.budget.Load()+int64(size) > s.budgetCap {
		return false // server-wide stroke memory budget exhausted
	}
	var last []byte
	if n := len(cur.chunks); n > 0 {
		last = cur.chunks[n-1]
	}
	if last == nil || cap(last)-len(last) < size {
		last = make([]byte, 0, max(logChunkSize, size))
		cur.chunks = append(cur.chunks, last)
	}
	last = binary.LittleEndian.AppendUint32(last, t)
	last = binary.LittleEndian.AppendUint16(last, uint16(len(frame)))
	last = append(last, frame...)
	cur.chunks[len(cur.chunks)-1] = last
	cur.count++
	cur.bytes += size
	cur.replay = nil
	s.account(size)
	if t > cur.duration {
		cur.duration = t
	}
	return true
}

// setDuration records the drawing duration of round (never shrinks it).
func (s *strokeStore) setDuration(round int, ms uint32) {
	if r := s.get(round); r != nil && ms > r.duration {
		r.duration = ms
		r.replay = nil
	}
}

// encode returns the LOG frame for round. A missing (never recorded or
// dropped) round yields an empty log. For snapshots, minDuration lets the
// caller report the elapsed time of the running round.
//
// Replay logs (kind=replay, minDuration 0) are cached until the round
// changes: every requester shares the same immutable slice, so repeated
// replay requests cost no extra memory. Callers must not modify the result.
func (s *strokeStore) encode(kind byte, round int, minDuration uint32) []byte {
	r := s.get(round)
	cacheable := r != nil && kind == proto.LogReplay && minDuration == 0
	if cacheable && r.replay != nil {
		return r.replay
	}
	dur := minDuration
	count, size := 0, 0
	if r != nil {
		dur = max(dur, r.duration)
		count, size = r.count, r.bytes
	}
	b := make([]byte, 0, proto.LogHeaderSize+size)
	b = append(b, proto.OpLog, kind)
	b = binary.LittleEndian.AppendUint16(b, uint16(round))
	b = binary.LittleEndian.AppendUint32(b, dur)
	b = binary.LittleEndian.AppendUint32(b, uint32(count))
	if r != nil {
		for _, c := range r.chunks {
			b = append(b, c...)
		}
	}
	if cacheable {
		r.replay = b
	}
	return b
}

// each calls fn for every stored entry of round, in order, with its index
// and RELAY frame (the slice aliases the store: do not keep or modify it).
func (s *strokeStore) each(round int, fn func(i int, t uint32, frame []byte)) {
	r := s.get(round)
	if r == nil {
		return
	}
	i := 0
	for _, c := range r.chunks {
		for off := 0; off+6 <= len(c); {
			t := binary.LittleEndian.Uint32(c[off:])
			n := int(binary.LittleEndian.Uint16(c[off+4:]))
			if off+6+n > len(c) {
				break
			}
			fn(i, t, c[off+6:off+6+n])
			off += 6 + n
			i++
		}
	}
}

// count is the number of stored entries of round.
func (s *strokeStore) count(round int) int {
	if r := s.get(round); r != nil {
		return r.count
	}
	return 0
}

// encodeFiltered builds a LOG of the entries of round that keep accepts.
func (s *strokeStore) encodeFiltered(kind byte, round int, minDuration uint32, keep func(i int, frame []byte) bool) []byte {
	var entries []proto.LogEntry
	dur := minDuration
	if r := s.get(round); r != nil {
		dur = max(dur, r.duration)
	}
	s.each(round, func(i int, t uint32, frame []byte) {
		if keep(i, frame) {
			entries = append(entries, proto.LogEntry{T: t, Frame: frame})
		}
	})
	return proto.EncodeLog(kind, uint16(round), dur, entries)
}
