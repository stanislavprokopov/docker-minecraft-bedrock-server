package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"sort"
	"sync"
	"syscall"
	"time"
)

const (
	consoleBacklog = 1000
	pollInterval   = 250 * time.Millisecond
)

// Line is one line of server console output.
type Line struct {
	Seq   uint64
	Time  string // "2026-12-12 22:57:40", empty for lines without a BDS timestamp
	Level string // INFO, WARN, ERROR, ...
	Msg   string
	Raw   string
}

type Player struct {
	Name  string
	XUID  string
	Since time.Time
}

var (
	bdsLineRe = regexp.MustCompile(`^\[(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)(?::\d+)? ([A-Z]+)\] ?(.*)$`)
	playerRe  = regexp.MustCompile(`^Player (connected|disconnected): ([^,]+?),\s*xuid:\s*(\d*)`)
)

func ParseLine(raw string) Line {
	l := Line{Raw: raw, Msg: raw}
	if m := bdsLineRe.FindStringSubmatch(raw); m != nil {
		l.Time, l.Level, l.Msg = m[1], m[2], m[3]
	}
	return l
}

// Console follows the file that the entry script tees the server output into.
type Console struct {
	path   string
	server *Server

	mu      sync.Mutex
	lines   []Line
	seq     uint64
	subs    map[chan Line]struct{}
	players map[string]Player
	started bool

	offset  int64
	inode   uint64
	partial []byte
}

func NewConsole(path string, server *Server) *Console {
	return &Console{
		path:    path,
		server:  server,
		subs:    map[chan Line]struct{}{},
		players: map[string]Player{},
	}
}

func (c *Console) Run(ctx context.Context) {
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		c.poll()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *Console) poll() {
	f, err := os.Open(c.path)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	var inode uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		inode = st.Ino
	}
	if inode != c.inode || fi.Size() < c.offset {
		// the log was rotated at container start or truncated
		c.inode, c.offset, c.partial = inode, 0, nil
		c.mu.Lock()
		c.players = map[string]Player{}
		c.started = false
		c.mu.Unlock()
	}
	if fi.Size() == c.offset {
		return
	}
	if _, err := f.Seek(c.offset, io.SeekStart); err != nil {
		return
	}
	buf, err := io.ReadAll(io.LimitReader(f, fi.Size()-c.offset))
	if err != nil {
		return
	}
	c.offset += int64(len(buf))
	data := append(c.partial, buf...)
	last := bytes.LastIndexByte(data, '\n')
	if last < 0 {
		c.partial = data
		return
	}
	c.partial = append([]byte(nil), data[last+1:]...)
	for _, raw := range bytes.Split(data[:last], []byte("\n")) {
		c.add(string(bytes.TrimRight(raw, "\r")))
	}
}

func (c *Console) add(raw string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	l := ParseLine(raw)
	l.Seq = c.seq
	c.lines = append(c.lines, l)
	if len(c.lines) > consoleBacklog {
		c.lines = append([]Line(nil), c.lines[len(c.lines)-consoleBacklog:]...)
	}

	switch {
	case l.Msg == "Server started.":
		c.started = true
	case l.Msg == "Stopping server..." || l.Msg == "Quit correctly":
		c.started = false
		c.players = map[string]Player{}
	}
	if m := playerRe.FindStringSubmatch(l.Msg); m != nil {
		if m[1] == "connected" {
			c.players[m[2]] = Player{Name: m[2], XUID: m[3], Since: time.Now()}
		} else {
			delete(c.players, m[2])
		}
	}

	for ch := range c.subs {
		select {
		case ch <- l:
		default:
			// a slow reader misses lines rather than blocking the console
		}
	}
}

// Lines returns the most recent lines, at most n.
func (c *Console) Lines(n int) []Line {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n > len(c.lines) {
		n = len(c.lines)
	}
	return append([]Line(nil), c.lines[len(c.lines)-n:]...)
}

func (c *Console) Players() []Player {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Player, 0, len(c.players))
	for _, p := range c.players {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Started reports whether the log shows that the server finished starting.
func (c *Console) Started() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.started
}

func (c *Console) Subscribe() chan Line {
	ch := make(chan Line, 256)
	c.mu.Lock()
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch
}

func (c *Console) Unsubscribe(ch chan Line) {
	c.mu.Lock()
	delete(c.subs, ch)
	c.mu.Unlock()
}

// Exec sends a command and returns the lines that the server prints in response.
// BDS answers on the console without any request id, so the response is whatever is printed
// right after the command, until the output goes quiet.
func (c *Console) Exec(ctx context.Context, cmd string, timeout time.Duration) ([]Line, error) {
	ch := c.Subscribe()
	defer c.Unsubscribe(ch)
	if err := c.server.Send(cmd); err != nil {
		return nil, err
	}
	var out []Line
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	var quiet <-chan time.Time
	for {
		select {
		case l := <-ch:
			out = append(out, l)
			// responses are usually one line; wait a little for more
			quiet = time.After(300 * time.Millisecond)
		case <-quiet:
			return out, nil
		case <-deadline.C:
			return out, nil
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}
