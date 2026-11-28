package proto

import (
	"encoding/binary"
	"errors"
)

// Binary stroke ops.
const (
	OpBegin  byte = 1
	OpPoints byte = 2
	OpEnd    byte = 3
	OpUndo   byte = 4
	OpClear  byte = 5
	OpLog    byte = 11
)

// LOG kinds.
const (
	LogSnapshot byte = 0
	LogReplay   byte = 1
	LogBatch    byte = 2 // strokes held back by the visibility setting: apply without reset
)

// Board geometry and palette limits (sections 5.1, 5.3).
const (
	BoardW            = 1000
	BoardH            = 750
	MaxPointsPerFrame = 64
	// NumColors: 16 base colours plus 8 palette blocks of 8 (cosmetic
	// palettes, see economy.PaletteBlocks); the hub checks a non-base colour
	// against the author's equipped palette.
	NumColors = 16 + 8*8
	NumSizes  = 4
)

// Frame sizes.
const (
	beginLen     = 7
	pointsHdrLen = 2
	pointLen     = 4
	relayHdrLen  = 3 // op, canvas, author
	logHdrLen    = 1 + 1 + 2 + 4 + 4
	logEntryHdr  = 4 + 2
)

// ErrBadFrame is returned for malformed binary frames.
var ErrBadFrame = errors.New("proto: bad frame")

// Point is a board coordinate.
type Point struct{ X, Y int16 }

// Frame is a decoded stroke frame. For BEGIN, Points holds exactly the start
// point; for POINTS it holds 1..64 points; otherwise it is empty.
type Frame struct {
	Op     byte
	Color  byte
	Size   byte
	Points []Point
}

// PointCount is the number of points the frame contributes to a stroke.
func (f Frame) PointCount() int { return len(f.Points) }

func clamp(v int16, hi int16) int16 {
	if v < 0 {
		return 0
	}
	if v > hi {
		return hi
	}
	return v
}

func readPoint(b []byte) Point {
	x := int16(binary.LittleEndian.Uint16(b))
	y := int16(binary.LittleEndian.Uint16(b[2:]))
	return Point{X: clamp(x, BoardW), Y: clamp(y, BoardH)}
}

func appendPoint(dst []byte, p Point) []byte {
	dst = binary.LittleEndian.AppendUint16(dst, uint16(p.X))
	return binary.LittleEndian.AppendUint16(dst, uint16(p.Y))
}

// DecodeClientFrame validates and decodes a client → server binary frame.
// Lengths must match exactly, colour/size must be in range and
// coordinates are clamped to the board.
func DecodeClientFrame(b []byte) (Frame, error) {
	if len(b) == 0 {
		return Frame{}, ErrBadFrame
	}
	op := b[0]
	switch op {
	case OpBegin:
		if len(b) != beginLen {
			return Frame{}, ErrBadFrame
		}
		color, size := b[1], b[2]
		if color >= NumColors || size >= NumSizes {
			return Frame{}, ErrBadFrame
		}
		return Frame{Op: op, Color: color, Size: size, Points: []Point{readPoint(b[3:])}}, nil
	case OpPoints:
		if len(b) < pointsHdrLen {
			return Frame{}, ErrBadFrame
		}
		n := int(b[1])
		if n < 1 || n > MaxPointsPerFrame || len(b) != pointsHdrLen+pointLen*n {
			return Frame{}, ErrBadFrame
		}
		pts := make([]Point, n)
		for i := range pts {
			pts[i] = readPoint(b[pointsHdrLen+pointLen*i:])
		}
		return Frame{Op: op, Points: pts}, nil
	case OpEnd, OpUndo, OpClear:
		if len(b) != 1 {
			return Frame{}, ErrBadFrame
		}
		return Frame{Op: op}, nil
	}
	return Frame{}, ErrBadFrame
}

// EncodeClientFrame encodes f in the client → server layout (used by tests and
// tooling). Points beyond 64 in a POINTS frame are an error.
func EncodeClientFrame(f Frame) ([]byte, error) {
	return f.appendPayload([]byte{f.Op})
}

// appendPayload appends everything after the op byte.
func (f Frame) appendPayload(dst []byte) ([]byte, error) {
	switch f.Op {
	case OpBegin:
		if len(f.Points) != 1 || f.Color >= NumColors || f.Size >= NumSizes {
			return nil, ErrBadFrame
		}
		dst = append(dst, f.Color, f.Size)
		return appendPoint(dst, f.Points[0]), nil
	case OpPoints:
		n := len(f.Points)
		if n < 1 || n > MaxPointsPerFrame {
			return nil, ErrBadFrame
		}
		dst = append(dst, byte(n))
		for _, p := range f.Points {
			dst = appendPoint(dst, p)
		}
		return dst, nil
	case OpEnd, OpUndo, OpClear:
		return dst, nil
	}
	return nil, ErrBadFrame
}

// EncodeRelay encodes f as a server → client RELAY frame:
// op, canvas, author, payload.
func EncodeRelay(f Frame, canvas, author byte) ([]byte, error) {
	dst := make([]byte, 0, relayHdrLen+pointsHdrLen-1+pointLen*len(f.Points)+2)
	dst = append(dst, f.Op, canvas, author)
	return f.appendPayload(dst)
}

// DecodeRelay decodes a RELAY frame.
func DecodeRelay(b []byte) (f Frame, canvas, author byte, err error) {
	if len(b) < relayHdrLen {
		return Frame{}, 0, 0, ErrBadFrame
	}
	// Re-assemble the client layout (op + payload) and reuse its validation.
	buf := make([]byte, 0, len(b)-2)
	buf = append(buf, b[0])
	buf = append(buf, b[relayHdrLen:]...)
	f, err = DecodeClientFrame(buf)
	if err != nil {
		return Frame{}, 0, 0, err
	}
	return f, b[1], b[2], nil
}

// LogEntry is one stored RELAY frame with its time offset.
type LogEntry struct {
	T     uint32 // ms since the round's drawing started
	Frame []byte // RELAY frame
}

// LogEntrySize is the encoded size of an entry carrying a frame of n bytes.
func LogEntrySize(n int) int { return logEntryHdr + n }

// LogHeaderSize is the size of the LOG header.
const LogHeaderSize = logHdrLen

// Log is a decoded LOG frame.
type Log struct {
	Kind       byte
	Round      uint16
	DurationMs uint32
	Entries    []LogEntry
}

// EncodeLog encodes a LOG frame. Entries whose frame exceeds
// 65535 bytes cannot be represented and are skipped (RELAY frames are at most
// a few hundred bytes, so this never happens in practice).
func EncodeLog(kind byte, round uint16, durationMs uint32, entries []LogEntry) []byte {
	size := logHdrLen
	count := 0
	for _, e := range entries {
		if len(e.Frame) > 0xFFFF {
			continue
		}
		size += logEntryHdr + len(e.Frame)
		count++
	}
	b := make([]byte, 0, size)
	b = append(b, OpLog, kind)
	b = binary.LittleEndian.AppendUint16(b, round)
	b = binary.LittleEndian.AppendUint32(b, durationMs)
	b = binary.LittleEndian.AppendUint32(b, uint32(count))
	for _, e := range entries {
		if len(e.Frame) > 0xFFFF {
			continue
		}
		b = binary.LittleEndian.AppendUint32(b, e.T)
		b = binary.LittleEndian.AppendUint16(b, uint16(len(e.Frame)))
		b = append(b, e.Frame...)
	}
	return b
}

// DecodeLog decodes a LOG frame. Entry frames alias b.
func DecodeLog(b []byte) (Log, error) {
	if len(b) < logHdrLen || b[0] != OpLog {
		return Log{}, ErrBadFrame
	}
	l := Log{
		Kind:       b[1],
		Round:      binary.LittleEndian.Uint16(b[2:]),
		DurationMs: binary.LittleEndian.Uint32(b[4:]),
	}
	count := binary.LittleEndian.Uint32(b[8:])
	rest := b[logHdrLen:]
	// Every entry needs at least its header: bound the allocation by the input.
	if uint64(count) > uint64(len(rest)/logEntryHdr) {
		return Log{}, ErrBadFrame
	}
	l.Entries = make([]LogEntry, 0, count)
	for i := uint32(0); i < count; i++ {
		if len(rest) < logEntryHdr {
			return Log{}, ErrBadFrame
		}
		t := binary.LittleEndian.Uint32(rest)
		n := int(binary.LittleEndian.Uint16(rest[4:]))
		rest = rest[logEntryHdr:]
		if len(rest) < n {
			return Log{}, ErrBadFrame
		}
		l.Entries = append(l.Entries, LogEntry{T: t, Frame: rest[:n:n]})
		rest = rest[n:]
	}
	if len(rest) != 0 {
		return Log{}, ErrBadFrame
	}
	return l, nil
}
