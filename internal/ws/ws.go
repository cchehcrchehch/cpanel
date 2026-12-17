// Package ws is a minimal RFC 6455 WebSocket implementation (server side)
// built on the standard library. It supports text/binary frames, ping/pong,
// close and fragmented messages.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA

	maxFrameSize = 4 << 20
	wsGUID       = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

var ErrClosed = errors.New("websocket closed")

type Conn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func Upgrade(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	if !headerHasToken(r.Header.Get("Connection"), "upgrade") ||
		!strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("not a websocket upgrade request")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, errors.New("missing Sec-WebSocket-Key")
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("response writer does not support hijacking")
	}
	conn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}
	return &Conn{conn: conn, br: rw.Reader}, nil
}

func headerHasToken(value, token string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

func (c *Conn) ReadMessage() (byte, []byte, error) {
	var opcode byte
	var payload []byte
	for {
		fin, op, data, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case OpPing:
			_ = c.WriteMessage(OpPong, data)
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.WriteMessage(OpClose, nil)
			c.conn.Close()
			return OpClose, nil, ErrClosed
		case OpText, OpBinary:
			opcode = op
			payload = data
		case OpContinuation:
			if opcode == 0 {
				return 0, nil, errors.New("unexpected continuation frame")
			}
			payload = append(payload, data...)
			if len(payload) > maxFrameSize {
				return 0, nil, errors.New("message too large")
			}
		default:
			return 0, nil, fmt.Errorf("unknown opcode %d", op)
		}
		if fin {
			return opcode, payload, nil
		}
	}
}

func (c *Conn) readFrame() (bool, byte, []byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(c.br, head); err != nil {
		return false, 0, nil, err
	}
	fin := head[0]&0x80 != 0
	op := head[0] & 0x0F
	masked := head[1]&0x80 != 0
	length := uint64(head[1] & 0x7F)
	switch length {
	case 126:
		b := make([]byte, 2)
		if _, err := io.ReadFull(c.br, b); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(b))
	case 127:
		b := make([]byte, 8)
		if _, err := io.ReadFull(c.br, b); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(b)
	}
	if length > maxFrameSize {
		return false, 0, nil, errors.New("frame too large")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

func (c *Conn) WriteMessage(opcode byte, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	head := []byte{0x80 | (opcode & 0x0F)}
	n := len(data)
	switch {
	case n <= 125:
		head = append(head, byte(n))
	case n <= 0xFFFF:
		head = append(head, 126, byte(n>>8), byte(n))
	default:
		head = append(head, 127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		head = append(head, b[:]...)
	}
	if _, err := c.conn.Write(head); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) WriteText(s string) error { return c.WriteMessage(OpText, []byte(s)) }

func (c *Conn) Close() error {
	_ = c.WriteMessage(OpClose, nil)
	return c.conn.Close()
}

func (c *Conn) SetDeadline(t time.Time) error { return c.conn.SetDeadline(t) }
