package ws

import (
	"bufio"
	"net"
	"strings"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c1 := &Conn{conn: a}
	c2 := &Conn{conn: b}
	c2.br = bufio.NewReader(b)

	cases := []struct {
		op   byte
		data []byte
	}{
		{OpText, []byte("hello")},
		{OpBinary, []byte(strings.Repeat("x", 300))},
		{OpText, []byte(strings.Repeat("y", 70000))},
	}
	for _, tc := range cases {
		go func(op byte, data []byte) { _ = c1.WriteMessage(op, data) }(tc.op, tc.data)
		op, data, err := c2.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if op != tc.op || string(data) != string(tc.data) {
			t.Fatalf("round trip mismatch: op=%d len=%d", op, len(data))
		}
	}
}

func TestMaskedFrameDecode(t *testing.T) {
	// A client frame is masked; readFrame must unmask it.
	payload := []byte("ping")
	mask := [4]byte{1, 2, 3, 4}
	raw := []byte{0x81, 0x80 | byte(len(payload))}
	raw = append(raw, mask[:]...)
	for i, b := range payload {
		raw = append(raw, b^mask[i%4])
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &Conn{conn: b, br: bufio.NewReader(b)}
	go func() { _, _ = a.Write(raw) }()
	op, data, err := c.ReadMessage()
	if err != nil || op != OpText || string(data) != "ping" {
		t.Fatalf("masked frame = %d %q %v", op, data, err)
	}
}
