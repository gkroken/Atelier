package launcher

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/backend"
)

// ErrOutputOff: reading a session's output is off (admin.showSessionOutput), or the
// backend can't.
var ErrOutputOff = errors.New("session output isn't available")

// Output limits: the lines an admin sees, and the longest line (in characters).
const (
	OutputLines   = 50
	outputLineMax = 500
	outputTimeout = 10 * time.Second
)

// OutputEnabled says whether administrators may read sessions' output here.
func (l *Launcher) OutputEnabled() bool {
	_, ok := l.be.(backend.OutputReader)
	return l.opts.ShowOutput && ok
}

// AdminOutput is the last OutputLines lines session id wrote, for an administrator,
// cleaned for display (CleanOutput). Each read is recorded with the admin's name:
// the output is the user's, and can hold anything they printed.
func (l *Launcher) AdminOutput(ctx context.Context, actor, id string) ([]string, error) {
	if !l.OutputEnabled() {
		return nil, ErrOutputOff
	}
	s, err := l.AdminGet(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if s.ContainerID == "" {
		return nil, nil
	}
	octx, cancel := context.WithTimeout(ctx, outputTimeout)
	defer cancel()
	raw, err := l.be.(backend.OutputReader).Output(octx, s.ContainerID, OutputLines)
	if err != nil {
		return nil, fmt.Errorf("output of session %s: %w", id, err)
	}
	l.recordAs(audit.SessionOutputViewed, s.Owner, actor, id)
	return CleanOutput(raw, OutputLines), nil
}

// CleanOutput turns a terminal-bound log into plain lines: escape sequences (colours,
// cursor moves) and other control characters go, a carriage return keeps what was
// written after it (as a terminal shows a progress line), invalid UTF-8 becomes U+FFFD,
// lines are cut at outputLineMax characters, and only the last max lines are kept.
func CleanOutput(raw []byte, max int) []string {
	text := strings.ToValidUTF8(string(raw), "\uFFFD")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	for i, ln := range lines {
		ln = stripEscapes(strings.TrimSuffix(ln, "\r"))
		if j := strings.LastIndexByte(ln, '\r'); j >= 0 {
			ln = ln[j+1:]
		}
		ln = strings.Map(func(r rune) rune {
			if r == '\t' || !unicode.IsControl(r) {
				return r
			}
			return -1
		}, ln)
		if utf8.RuneCountInString(ln) > outputLineMax {
			ln = string([]rune(ln)[:outputLineMax]) + "…"
		}
		lines[i] = ln
	}
	return lines
}

// stripEscapes removes ANSI escape sequences: CSI (ESC [ ... final byte), OSC (ESC ]
// ... BEL or ESC \\), and two-byte ESC sequences.
func stripEscapes(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
		case ']':
			j := i + 2
			for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
				j++
			}
			if j < len(s) && s[j] == 0x1b {
				j++
			}
			i = j
		default:
			i++
		}
	}
	return b.String()
}
