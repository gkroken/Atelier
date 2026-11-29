package proxy

import "encoding/binary"

// wsFrames counts, in the stream a browser sends on a websocket (RFC 6455), the bytes
// of data frames only: text, binary, continuation (and the reserved non-control
// opcodes), header included. Control frames (ping, pong, close) count for nothing:
// they are the protocol keeping the connection alive, not the user. Jupyter Server
// pings each websocket every 30 s and the browser's 6-byte pongs were the only frames
// an idle JupyterLab tab sent (measured 2026-11-29).
//
// It reads frames from the first byte after the upgrade (browsers send none before
// the 101 response). On anything that breaks the framing rules it gives up and counts
// every byte from then on: a parser lost in the stream may only make a session look
// busier, never idle.
type wsFrames struct {
	hdr  [14]byte
	hn   int    // header bytes held
	left uint64 // payload bytes still to come in the current frame
	data bool   // the current frame is a data frame
	lost bool   // framing broken: count everything
}

// feed reads the next bytes of the stream and returns how many count as data.
func (f *wsFrames) feed(b []byte) int {
	if f.lost {
		return len(b)
	}
	n := 0
	for len(b) > 0 {
		if f.left > 0 {
			k := len(b)
			if uint64(k) > f.left {
				k = int(f.left)
			}
			if f.data {
				n += k
			}
			f.left -= uint64(k)
			b = b[k:]
			continue
		}
		f.hdr[f.hn] = b[0]
		f.hn++
		b = b[1:]
		if f.hn < 2 || f.hn < f.headerLen() {
			continue
		}
		opcode := f.hdr[0] & 0x0f
		var size uint64
		switch l7 := f.hdr[1] & 0x7f; l7 {
		case 126:
			size = uint64(binary.BigEndian.Uint16(f.hdr[2:4]))
		case 127:
			size = binary.BigEndian.Uint64(f.hdr[2:10])
		default:
			size = uint64(l7)
		}
		control := opcode >= 8
		// RFC 6455 5.5: control frames are unfragmented and at most 125 bytes. A
		// 64-bit length has its top bit clear.
		if control && (size > 125 || f.hdr[0]&0x80 == 0) || size>>63 != 0 {
			f.lost = true
			return n + f.hn + len(b)
		}
		f.data = !control
		if f.data {
			n += f.hn
		}
		f.left, f.hn = size, 0
	}
	return n
}

// headerLen is the length of the current frame's header, once its first two bytes
// are in: 2, plus the extended length, plus the mask key (browsers always mask).
func (f *wsFrames) headerLen() int {
	n := 2
	switch f.hdr[1] & 0x7f {
	case 126:
		n += 2
	case 127:
		n += 8
	}
	if f.hdr[1]&0x80 != 0 {
		n += 4
	}
	return n
}
