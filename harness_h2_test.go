package notifier_test

// A raw HTTP/2-over-TLS receiver (spec §5.3) for behaviour http.Server will
// not produce: resetting a stream after reading the whole request, GOAWAY on
// demand, and resetting a stream after part of its body. Frames are written
// by hand (encoding/binary); a separate goroutine writes, so reading never
// stops (harness rule 4). ":status 200" is the HPACK static index 8 (0x88).

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const (
	frData         = 0x0
	frHeaders      = 0x1
	frRSTStream    = 0x3
	frSettings     = 0x4
	frPing         = 0x6
	frGoAway       = 0x7
	flagEndStream  = 0x1
	flagAck        = 0x1
	flagEndHeaders = 0x4
	codeProtocol   = 0x1
	codeRefused    = 0x7
)

// h2Reply is how the receiver answers a complete request.
type h2Reply int

const (
	h2OK          h2Reply = iota // :status 200, END_STREAM
	h2RSTProtocol                // RST_STREAM(PROTOCOL_ERROR) after reading it all
	h2RSTRefused                 // RST_STREAM(REFUSED_STREAM) after reading it all
	h2GoAwayBelow                // GOAWAY with a last-stream-ID below this stream
	h2CloseConn                  // close the whole connection without an answer
	h2Hold                       // no answer: the stream stays open
)

// resendCap bounds the scripted replies: from the (resendCap+1)-th complete
// request (or part-way reset) on, the receiver answers normally. A client that resends without limit
// (Go 1.26 with a replayable body, ticket 02 F2) then ends and fails a test's
// request count, instead of looping forever in zero fake time.
const resendCap = 50

type h2Frame struct {
	typ, flags byte
	stream     uint32
	payload    []byte
}

type h2Conn struct {
	send    func(h2Frame)
	headers int // request HEADERS frames on this connection
}

type h2Receiver struct {
	mu sync.Mutex
	// reply decides the answer to the n-th complete request (1-based, over
	// all connections). nil means h2OK.
	reply func(n int) h2Reply
	// rstOnPartial resets a stream (PROTOCOL_ERROR) on its first DATA frame
	// that does not end it, so only part of the body was read.
	rstOnPartial bool
	headers      int // request HEADERS frames, over all connections
	complete     int // requests read to END_STREAM
	partialRSTs  int // streams reset part-way through their body
	conns        []*h2Conn
}

func (h *h2Receiver) Headers() int { h.mu.Lock(); defer h.mu.Unlock(); return h.headers }

// ConnHeaders returns the request HEADERS count per connection, in accept order.
func (h *h2Receiver) ConnHeaders() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]int, len(h.conns))
	for i, c := range h.conns {
		out[i] = c.headers
	}
	return out
}

// GoAway sends GOAWAY(lastStream, NO_ERROR) on connection i without closing it.
func (h *h2Receiver) GoAway(i int, lastStream uint32) {
	h.mu.Lock()
	c := h.conns[i]
	h.mu.Unlock()
	c.send(h2Frame{frGoAway, 0, 0, goAwayPayload(lastStream)})
}

// goAwayPayload is a GOAWAY frame body: the last stream ID and NO_ERROR.
func goAwayPayload(lastStream uint32) []byte {
	var p [8]byte
	binary.BigEndian.PutUint32(p[0:], lastStream)
	return p[:]
}

func writeFrame(w *bufio.Writer, f h2Frame) error {
	var hdr [9]byte
	n := len(f.payload)
	hdr[0], hdr[1], hdr[2] = byte(n>>16), byte(n>>8), byte(n)
	hdr[3], hdr[4] = f.typ, f.flags
	binary.BigEndian.PutUint32(hdr[5:], f.stream&0x7fffffff)
	w.Write(hdr[:])
	w.Write(f.payload)
	return w.Flush()
}

func rstPayload(code uint32) []byte {
	var p [4]byte
	binary.BigEndian.PutUint32(p[:], code)
	return p[:]
}

// serve runs the receiver over TLS (ALPN h2 only) on m until the test ends.
func (h *h2Receiver) serve(t *testing.T, m *memnet, cert tls.Certificate) {
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}}
	serveRaw(t, m, func(c net.Conn) { h.serveConn(tls.Server(c, cfg)) })
}

func (h *h2Receiver) serveConn(c net.Conn) {
	out := make(chan h2Frame, 256)
	var sendMu sync.Mutex
	stopped := false
	conn := &h2Conn{send: func(f h2Frame) {
		sendMu.Lock()
		defer sendMu.Unlock()
		if !stopped {
			out <- f
		}
	}}
	h.mu.Lock()
	h.conns = append(h.conns, conn)
	h.mu.Unlock()

	written := make(chan struct{})
	go func() {
		defer close(written)
		bw := bufio.NewWriter(c)
		for f := range out {
			if writeFrame(bw, f) != nil {
				c.Close()
				for range out { // keep draining so senders never block
				}
				return
			}
		}
	}()
	defer func() {
		sendMu.Lock()
		stopped = true
		close(out)
		sendMu.Unlock()
		<-written
		c.Close()
	}()

	br := bufio.NewReader(c)
	if _, err := io.ReadFull(br, make([]byte, 24)); err != nil { // client preface
		return
	}
	conn.send(h2Frame{frSettings, 0, 0, nil})
	partialReset := map[uint32]bool{}
	for {
		var hdr [9]byte
		if _, err := io.ReadFull(br, hdr[:]); err != nil {
			return
		}
		n := int(hdr[0])<<16 | int(hdr[1])<<8 | int(hdr[2])
		typ, flags := hdr[3], hdr[4]
		stream := binary.BigEndian.Uint32(hdr[5:]) & 0x7fffffff
		payload := make([]byte, n)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		switch typ {
		case frSettings:
			if flags&flagAck == 0 {
				conn.send(h2Frame{frSettings, flagAck, 0, nil})
			}
			continue
		case frPing:
			if flags&flagAck == 0 {
				conn.send(h2Frame{frPing, flagAck, 0, payload})
			}
			continue
		case frHeaders:
			h.mu.Lock()
			h.headers++
			conn.headers++
			h.mu.Unlock()
		case frData:
			if flags&flagEndStream == 0 && h.rstOnPartial && !partialReset[stream] {
				h.mu.Lock()
				h.partialRSTs++
				capped := h.partialRSTs > resendCap
				h.mu.Unlock()
				if !capped {
					partialReset[stream] = true
					conn.send(h2Frame{frRSTStream, 0, stream, rstPayload(codeProtocol)})
				}
			}
		default:
			continue // WINDOW_UPDATE, RST_STREAM, PRIORITY, ...
		}
		if flags&flagEndStream == 0 || partialReset[stream] {
			continue
		}
		h.mu.Lock()
		h.complete++
		k := h.complete
		reply := h.reply
		h.mu.Unlock()
		act := h2OK
		if reply != nil && k <= resendCap {
			act = reply(k)
		}
		switch act {
		case h2OK:
			conn.send(h2Frame{frHeaders, flagEndHeaders | flagEndStream, stream, []byte{0x88}})
		case h2RSTProtocol:
			conn.send(h2Frame{frRSTStream, 0, stream, rstPayload(codeProtocol)})
		case h2RSTRefused:
			conn.send(h2Frame{frRSTStream, 0, stream, rstPayload(codeRefused)})
		case h2GoAwayBelow:
			conn.send(h2Frame{frGoAway, 0, 0, goAwayPayload(stream - 1)}) // this stream was not processed
		case h2CloseConn:
			return // the deferred cleanup closes the connection
		case h2Hold: // nothing is sent; the stream stays open
		}
	}
}

const h2Timeout = 5 * time.Second

// newEnvH2Raw builds an HTTPS client against a raw HTTP/2 receiver.
func newEnvH2Raw(t *testing.T, cfg notifier.Config, h *h2Receiver) *env {
	t.Helper()
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = h2Timeout
	}
	return newEnvTLS(t, cfg, func(m *memnet, cert tls.Certificate) { h.serve(t, m, cert) })
}
