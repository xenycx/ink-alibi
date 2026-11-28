package hub

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"inkalibi/internal/proto"
)

const (
	maxMessageSize = 16 << 10
	helloTimeout   = 10 * time.Second
	readTimeout    = 60 * time.Second
	pingInterval   = 25 * time.Second
	writeTimeout   = 10 * time.Second
	// outQueueSize bounds the per-client outbound queue. A 30-player room in
	// the drawing phase fans out ~29 drawers × 25 frames/s, so the queue holds
	// roughly half a second of relay traffic before the client is dropped.
	outQueueSize = 512

	// Control-message limits (per socket). Text messages other than ping
	// beyond the bucket are dropped with at most one rate_limited error per
	// controlErrEvery, so a flood cannot turn into a state broadcast storm.
	controlPerSec   = 20
	controlBurst    = 40
	controlErrEvery = time.Second
	replayPerSec    = 0.5 // per player (per socket for observers)
	replayBurst     = 3
	resumePerSec    = 1 // per player
	resumeBurst     = 3

	// maxQueuedBytes bounds the bytes waiting in one client's queue (LOG
	// snapshots and replays can be MiBs each); beyond it the client is dropped.
	maxQueuedBytes = 8 << 20
)

type outMsg struct {
	data   []byte
	binary bool
	close  bool // write a close frame and stop after the preceding messages
}

// client is one WebSocket. Its exported-to-room state (which player it is)
// lives in the room; the client itself only knows its transport.
type client struct {
	h     *Hub
	conn  *websocket.Conn
	ip    string
	admin bool // valid admin cookie at upgrade time

	out        chan outMsg
	queued     atomic.Int64  // bytes in out (enqueued, not yet written)
	done       chan struct{} // closed by kill
	writerDone chan struct{} // closed when the writer goroutine exits
	killOnce   sync.Once

	// Owned by the read pump goroutine.
	room      *room
	strokes   *strokeLimiter
	control   *bucket   // text messages except ping
	replays   *bucket   // observer replay requests (room goroutine only)
	lastRLErr time.Time // last rate_limited error sent for control messages
}

// roomMsgTypes are the client message types the room handles;
// anything else is answered in the read pump without touching the room.
var roomMsgTypes = map[string]bool{
	proto.TypeSettings: true, proto.TypeStart: true, proto.TypeKick: true,
	proto.TypeVote: true, proto.TypeNight: true, proto.TypeChat: true,
	proto.TypeAgain: true, proto.TypeReplay: true, proto.TypeLeave: true,
	proto.TypeAvatar: true, proto.TypeStamp: true, proto.TypeReact: true, proto.TypeGuess: true,
	proto.TypeAIWords: true, proto.TypeTranslate: true,
}

func newClient(h *Hub, conn *websocket.Conn, ip string, admin bool) *client {
	return &client{
		h:          h,
		conn:       conn,
		ip:         ip,
		admin:      admin,
		out:        make(chan outMsg, outQueueSize),
		done:       make(chan struct{}),
		writerDone: make(chan struct{}),
		strokes:    newStrokeLimiter(),
		control:    newBucket(controlPerSec, controlBurst),
		replays:    newBucket(replayPerSec, replayBurst),
	}
}

// enqueue queues m without ever blocking. A full queue drops the client.
// Safe to call from any goroutine, also after the client died.
func (c *client) enqueue(m outMsg) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	n := int64(len(m.data))
	if c.queued.Add(n) > maxQueuedBytes {
		c.queued.Add(-n)
		c.h.log.Debug("client queue bytes over limit, dropping", "ip", c.ip)
		c.kill()
		return false
	}
	select {
	case c.out <- m:
		return true
	default:
		c.queued.Add(-n)
		c.h.log.Debug("client queue full, dropping", "ip", c.ip)
		c.kill()
		return false
	}
}

func (c *client) send(data []byte) bool {
	if data == nil {
		return false
	}
	return c.enqueue(outMsg{data: data})
}

func (c *client) sendBinary(data []byte) bool { return c.enqueue(outMsg{data: data, binary: true}) }

func (c *client) sendError(code string) { c.send(proto.ErrorMsg(code)) }

// sendAndClose queues data (if any) followed by a graceful close.
func (c *client) sendAndClose(data []byte) {
	if data != nil && !c.enqueue(outMsg{data: data}) {
		return
	}
	c.enqueue(outMsg{close: true})
}

// kill closes the socket immediately. Idempotent.
func (c *client) kill() {
	c.killOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingInterval)
	defer func() {
		ticker.Stop()
		c.kill()
		close(c.writerDone)
	}()
	for {
		select {
		case m := <-c.out:
			if m.close {
				_ = c.conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second))
				return
			}
			typ := websocket.TextMessage
			if m.binary {
				typ = websocket.BinaryMessage
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			err := c.conn.WriteMessage(typ, m.data)
			c.queued.Add(-int64(len(m.data)))
			if err != nil {
				return
			}
		case <-ticker.C:
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

// readPump runs in the HTTP handler goroutine: hello handshake, then decode
// and forward every message to the room.
func (c *client) readPump() {
	defer func() {
		if c.room != nil {
			c.room.post(discEv{c: c})
		}
		c.kill()
	}()
	conn := c.conn
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readTimeout))
	})

	typ, data, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var r *room
	if typ != websocket.TextMessage {
		c.sendAndClose(proto.ErrorMsg(proto.ErrBadRequest))
	} else if m, err := proto.ParseClient(data); err != nil || m.T != proto.TypeHello || m.V != proto.Version {
		c.sendAndClose(proto.ErrorMsg(proto.ErrBadRequest))
	} else {
		r = c.h.hello(c, m)
	}
	if r == nil {
		// The error and close frame are queued; keep draining input until the
		// writer closes the socket (or the hello deadline passes).
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}
	c.room = r
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))

	for {
		typ, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		now := time.Now()
		_ = conn.SetReadDeadline(now.Add(readTimeout))
		switch typ {
		case websocket.BinaryMessage:
			f, err := proto.DecodeClientFrame(data)
			if err != nil || !c.strokes.allow(now, f.PointCount()) {
				continue // invalid or over the rate limit: dropped silently
			}
			if !r.post(strokeEv{c: c, f: f}) {
				return
			}
		case websocket.TextMessage:
			m, err := proto.ParseClient(data)
			if err != nil || m.T == proto.TypeHello {
				c.sendError(proto.ErrBadRequest)
				continue
			}
			if m.T == proto.TypePing {
				c.send(proto.PongMsg)
				continue
			}
			if !c.control.allow(now, 1) {
				if now.Sub(c.lastRLErr) >= controlErrEvery {
					c.lastRLErr = now
					c.sendError(proto.ErrRateLimited)
				}
				continue
			}
			if !roomMsgTypes[m.T] {
				c.sendError(proto.ErrBadRequest)
				continue
			}
			if !r.post(msgEv{c: c, m: m}) {
				return
			}
		}
	}
}
