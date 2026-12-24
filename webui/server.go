package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// clock ticks per second used by /proc/<pid>/stat; 100 on all Linux platforms this image supports
const clockTicks = 100

// Server talks to the bedrock_server process that runs in the same container.
type Server struct {
	dataDir string

	sendMu sync.Mutex

	cpuMu      sync.Mutex
	lastPID    int
	lastTicks  uint64
	lastSample time.Time
	lastCPU    float64
}

func NewServer(dataDir string) *Server {
	return &Server{dataDir: dataDir}
}

// PID finds the server process the same way bin/send-command does: by its executable, which is
// /data/bedrock_server-<version>, or box64 when the server is emulated on arm64.
func (s *Server) PID() int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	prefix := filepath.Join(s.dataDir, "bedrock_server")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		if err != nil {
			continue
		}
		if strings.HasPrefix(exe, prefix) {
			return pid
		}
		if exe == "/usr/local/bin/box64" {
			cmdline, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
			if strings.Contains(string(cmdline), "bedrock_server") {
				return pid
			}
		}
	}
	return 0
}

var ErrNotRunning = errors.New("the Bedrock server is not running")

// ValidateCommand rejects input that could inject more than one console line.
func ValidateCommand(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	cmd = strings.TrimPrefix(cmd, "/")
	if cmd == "" {
		return "", errors.New("the command is empty")
	}
	if len(cmd) > 4096 {
		return "", errors.New("the command is too long")
	}
	for _, r := range cmd {
		if unicode.IsControl(r) {
			return "", errors.New("the command contains control characters")
		}
	}
	return cmd, nil
}

// Send writes one command line to the server's standard input.
func (s *Server) Send(cmd string) error {
	cmd, err := ValidateCommand(cmd)
	if err != nil {
		return err
	}
	pid := s.PID()
	if pid == 0 {
		return ErrNotRunning
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	f, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/0", pid), os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("unable to open the server console: %w", err)
	}
	defer f.Close()
	_, err = f.WriteString(cmd + "\n")
	return err
}

// Properties reads server.properties. Later duplicates win, like in BDS.
func (s *Server) Properties() map[string]string {
	props := map[string]string{}
	f, err := os.Open(filepath.Join(s.dataDir, "server.properties"))
	if err != nil {
		return props
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if ok {
			props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return props
}

func (s *Server) LevelName() string {
	if n := s.Properties()["level-name"]; n != "" {
		return n
	}
	return "Bedrock level"
}

// Binary returns the newest server executable, /data/bedrock_server-<version>.
func (s *Server) Binary() string {
	matches, _ := filepath.Glob(filepath.Join(s.dataDir, "bedrock_server-*"))
	sort.Strings(matches)
	if len(matches) == 0 {
		return ""
	}
	return matches[len(matches)-1]
}

// Version is taken from the executable name, bedrock_server-<version>.
func (s *Server) Version() string {
	return strings.TrimPrefix(filepath.Base(s.Binary()), "bedrock_server-")
}

// Ping is what the server reports about itself.
type Ping struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	Level      string `json:"level"`
	Players    int    `json:"players"`
	MaxPlayers int    `json:"maxPlayers"`
	GameType   int    `json:"gameType"`
}

var monitorRe = regexp.MustCompile(`version=(\S+)\s+online=(\d+)\s+max=(\d+)`)

// Ping asks the running server for its status: over the NetherNet HTTP endpoint, or with mc-monitor for RakNet.
func (s *Server) Ping(ctx context.Context, port string) (*Ping, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/v1/join", nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		defer resp.Body.Close()
		var p Ping
		if resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&p) == nil {
			return &p, nil
		}
	}
	out, err := exec.CommandContext(ctx, "mc-monitor", "status-bedrock", "--host", "127.0.0.1", "--port", port).Output()
	if err != nil {
		return nil, err
	}
	m := monitorRe.FindStringSubmatch(string(out))
	if m == nil {
		return nil, fmt.Errorf("unexpected mc-monitor output: %s", out)
	}
	p := &Ping{Version: m[1]}
	p.Players, _ = strconv.Atoi(m[2])
	p.MaxPlayers, _ = strconv.Atoi(m[3])
	return p, nil
}

// ProcStats are the resource figures of the server process.
type ProcStats struct {
	CPUPercent float64
	RSSBytes   uint64
	Uptime     time.Duration
	Threads    int
}

// Stats reads /proc. CPU usage is averaged over the time since the previous call.
func (s *Server) Stats(pid int) (*ProcStats, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil, err
	}
	// the command name can contain spaces, so fields are counted after the closing parenthesis
	i := strings.LastIndexByte(string(stat), ')')
	if i < 0 {
		return nil, errors.New("unexpected /proc stat format")
	}
	fields := strings.Fields(string(stat[i+1:]))
	if len(fields) < 22 {
		return nil, errors.New("unexpected /proc stat format")
	}
	// fields[0] is field 3 (state) of proc(5)
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	threads, _ := strconv.Atoi(fields[17])
	start, _ := strconv.ParseUint(fields[19], 10, 64)
	rssPages, _ := strconv.ParseUint(fields[21], 10, 64)

	st := &ProcStats{
		RSSBytes: rssPages * uint64(os.Getpagesize()),
		Threads:  threads,
	}
	if up, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(up)); len(f) > 0 {
			sysUp, _ := strconv.ParseFloat(f[0], 64)
			st.Uptime = time.Duration((sysUp - float64(start)/clockTicks) * float64(time.Second)).Truncate(time.Second)
		}
	}

	ticks := utime + stime
	now := time.Now()
	s.cpuMu.Lock()
	defer s.cpuMu.Unlock()
	if s.lastPID != pid {
		s.lastPID, s.lastTicks, s.lastSample, s.lastCPU = pid, ticks, now, 0
	} else if elapsed := now.Sub(s.lastSample); elapsed > 500*time.Millisecond {
		s.lastCPU = float64(ticks-s.lastTicks) / clockTicks / elapsed.Seconds() * 100
		s.lastTicks, s.lastSample = ticks, now
	}
	st.CPUPercent = s.lastCPU
	return st, nil
}

// SystemStats are figures of the container and host.
type SystemStats struct {
	Load1, Load5, Load15 float64
	CPUs                 int
	MemTotal             uint64 // container limit when there is one, otherwise host memory
	MemLimited           bool
}

func ReadSystemStats() SystemStats {
	var st SystemStats
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fmt.Sscanf(string(b), "%f %f %f", &st.Load1, &st.Load5, &st.Load15)
	}
	st.CPUs = numCPU()
	if b, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if v, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
			st.MemTotal, st.MemLimited = v, true
		}
	}
	if st.MemTotal == 0 {
		if f, err := os.Open("/proc/meminfo"); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				var kb uint64
				if n, _ := fmt.Sscanf(sc.Text(), "MemTotal: %d kB", &kb); n == 1 {
					st.MemTotal = kb * 1024
					break
				}
			}
			f.Close()
		}
	}
	return st
}

func numCPU() int {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\nprocessor") + boolInt(strings.HasPrefix(string(b), "processor"))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Addresses lists the non-loopback addresses of the container, which are the host's with network_mode: host.
func Addresses() []string {
	var out []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ipnet.IP.String())
	}
	return out
}

// MDNSNames returns the names that mdns-publish publishes, when it is enabled.
func MDNSNames(dataDir string) []string {
	if !isTrue(os.Getenv("ENABLE_MDNS")) {
		return nil
	}
	cmd := exec.Command("mdns-publish", "names")
	cmd.Dir = dataDir
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return strings.Fields(string(out))
}

// UPnPForwards lists the forwards that upnp-ports recorded, as "TCP 19132" or "UDP 29140->19140".
func UPnPForwards(dataDir string) []string {
	b, err := os.ReadFile(filepath.Join(dataDir, ".upnp-mappings"))
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		if f[1] == f[2] {
			out = append(out, f[0]+" "+f[1])
		} else {
			out = append(out, f[0]+" "+f[1]+"->"+f[2])
		}
	}
	return out
}

func isTrue(v string) bool {
	switch strings.ToLower(v) {
	case "true", "on", "1":
		return true
	}
	return false
}

var gameModes = map[int]string{0: "survival", 1: "creative", 2: "adventure", 3: "survival", 5: "default", 6: "spectator"}

func GameModeName(n int) string {
	if s, ok := gameModes[n]; ok {
		return s
	}
	return strconv.Itoa(n)
}
