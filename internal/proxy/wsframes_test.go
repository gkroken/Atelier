package proxy

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// wsFrame is one masked frame, as a browser sends it, with a payload of n bytes.
func wsFrame(opcode byte, fin bool, n int) []byte {
	var b bytes.Buffer
	first := opcode
	if fin {
		first |= 0x80
	}
	b.WriteByte(first)
	switch {
	case n <= 125:
		b.WriteByte(0x80 | byte(n))
	case n <= 0xffff:
		b.WriteByte(0x80 | 126)
		binary.Write(&b, binary.BigEndian, uint16(n))
	default:
		b.WriteByte(0x80 | 127)
		binary.Write(&b, binary.BigEndian, uint64(n))
	}
	b.Write([]byte{1, 2, 3, 4}) // mask key
	b.Write(bytes.Repeat([]byte{'d'}, n))
	return b.Bytes()
}

func TestWSFramesCountsDataFramesOnly(t *testing.T) {
	cat := func(fs ...[]byte) []byte { return bytes.Join(fs, nil) }
	text := wsFrame(0x1, true, 20)   // 26 bytes
	mid := wsFrame(0x2, false, 300)  // 308: 16-bit length
	big := wsFrame(0x0, true, 70000) // 70014: 64-bit length, continuation
	pong := wsFrame(0xA, true, 0)    // 6, as Chromium answers Jupyter's pings
	ping := wsFrame(0x9, true, 4)    // 10
	closing := wsFrame(0x8, true, 2) // 8
	for _, c := range []struct {
		name   string
		stream []byte
		want   int
	}{
		{"pongs", cat(pong, pong, pong), 0},
		{"text", text, 26},
		{"pongs around data", cat(pong, text, ping, pong), 26},
		{"fragmented, lengths 16 and 64 bit", cat(mid, pong, big), 308 + 70014},
		{"close", cat(text, closing), 26},
		// Broken framing: a control frame over 125 bytes, or fragmented. From there on
		// every byte counts.
		{"oversized control", cat(pong, wsFrame(0xA, true, 200), pong), 208 + 6},
		{"fragmented control", cat(wsFrame(0x9, false, 1), pong), 7 + 6},
	} {
		whole := (&wsFrames{}).feed(c.stream)
		f, split := &wsFrames{}, 0
		for i := range c.stream {
			split += f.feed(c.stream[i : i+1])
		}
		if whole != c.want || split != c.want {
			t.Errorf("%s: counted %d whole, %d byte by byte; want %d", c.name, whole, split, c.want)
		}
	}
}
