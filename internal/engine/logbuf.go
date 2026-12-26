package engine

import (
	"bytes"
	"strings"
	"sync"
)

const maxLogLines = 2000

// logBuf keeps the most recent output lines of a process.
type logBuf struct {
	mu      sync.Mutex
	lines   []string
	last    int64 // sequence number of the newest line
	partial []byte
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.partial = append(l.partial, p...)
	for {
		i := bytes.IndexByte(l.partial, '\n')
		if i < 0 {
			break
		}
		l.add(strings.TrimRight(string(l.partial[:i]), "\r"))
		l.partial = l.partial[i+1:]
	}
	if len(l.partial) > 16<<10 { // a "line" without end
		l.add(string(l.partial))
		l.partial = nil
	}
	return len(p), nil
}

func (l *logBuf) add(s string) {
	l.last++
	l.lines = append(l.lines, s)
	if len(l.lines) > maxLogLines {
		l.lines = append([]string(nil), l.lines[len(l.lines)-maxLogLines*3/4:]...)
	}
}

func (l *logBuf) note(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.add("[xtui] " + s)
}

func (l *logBuf) since(after int64) ([]string, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := min(l.last-after, int64(len(l.lines)))
	if n <= 0 {
		return nil, l.last
	}
	return append([]string(nil), l.lines[int64(len(l.lines))-n:]...), l.last
}
