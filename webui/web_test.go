package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseGameRules(t *testing.T) {
	lines := []Line{
		ParseLine("[2026-12-12 22:57:41:000 INFO] something else"),
		ParseLine("[2026-12-12 22:57:42:960 INFO] commandBlockOutput = true, pvp = false, randomTickSpeed = 1, playerWaypoints = everyone"),
	}
	rules := ParseGameRules(lines)
	if len(rules) != 4 {
		t.Fatalf("rules = %v", rules)
	}
	kinds := map[string]string{}
	for _, r := range rules {
		kinds[r.Name] = r.Kind + "=" + r.Value
	}
	want := map[string]string{"commandBlockOutput": "bool=true", "pvp": "bool=false", "randomTickSpeed": "int=1", "playerWaypoints": "text=everyone"}
	for k, v := range want {
		if kinds[k] != v {
			t.Errorf("%s = %q, want %q", k, kinds[k], v)
		}
	}
	if ParseGameRules([]Line{ParseLine("[x] Daytime is 153")}) != nil {
		t.Error("parsed rules from an unrelated line")
	}
}

func TestParseLine(t *testing.T) {
	l := ParseLine("[2026-12-12 22:57:48:872 ERROR] Unknown command: badcommand.")
	if l.Time != "2026-12-12 22:57:48" || l.Level != "ERROR" || l.Msg != "Unknown command: badcommand." {
		t.Errorf("%+v", l)
	}
	if l := ParseLine("Quit correctly"); l.Level != "" || l.Msg != "Quit correctly" {
		t.Errorf("%+v", l)
	}
}

func TestValidateCommand(t *testing.T) {
	if c, err := ValidateCommand("  /say hi "); err != nil || c != "say hi" {
		t.Errorf("got %q, %v", c, err)
	}
	for _, bad := range []string{"", "  ", "say hi\nstop", "say \x1b[31m"} {
		if _, err := ValidateCommand(bad); err == nil {
			t.Errorf("ValidateCommand(%q) accepted", bad)
		}
	}
}

func TestConsoleFollowsLogAndTracksPlayers(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "console.log")
	c := NewConsole(log, NewServer(dir))
	write := func(s string) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(s)
		f.Close()
	}
	write("[2026-12-12 22:57:40:316 INFO] Server started.\n[2026-12-12 22:58:00:000 INFO] Player connected: Steve Two, xuid: 2535412345678901\n[2026-12-12 22:58:01:000 INFO] partial")
	c.poll()
	if !c.Started() {
		t.Error("not started")
	}
	if p := c.Players(); len(p) != 1 || p[0].Name != "Steve Two" || p[0].XUID != "2535412345678901" {
		t.Errorf("players = %+v", p)
	}
	if n := len(c.Lines(100)); n != 2 {
		t.Errorf("lines = %d, want 2 (the partial line is held back)", n)
	}
	write(" line\n[2026-12-12 22:59:00:000 INFO] Player disconnected: Steve Two, xuid: 2535412345678901, pfid: abc\n")
	c.poll()
	lines := c.Lines(100)
	if len(lines) != 4 || lines[2].Msg != "partial line" {
		t.Errorf("lines = %+v", lines)
	}
	if len(c.Players()) != 0 {
		t.Error("player still online")
	}
	// rotation at container start
	os.Remove(log)
	write("[2026-12-12 23:00:00:000 INFO] Starting Server\n")
	c.poll()
	if c.Started() {
		t.Error("still started after rotation")
	}
}

func TestClean(t *testing.T) {
	ok := map[string]string{"": ".", "/": ".", "worlds/x": "worlds/x", "/a/../b": "b", "a\\b": "a/b", "../../etc/passwd": "etc/passwd"}
	for in, want := range ok {
		if got, err := Clean(in); err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestFileStoreStaysInRoot(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	os.Mkdir(data, 0o755)
	os.WriteFile(filepath.Join(base, "secret"), []byte("secret"), 0o644)
	os.Symlink(filepath.Join(base, "secret"), filepath.Join(data, "link"))
	fsStore, err := NewFileStore(data)
	if err != nil {
		t.Fatal(err)
	}
	defer fsStore.Close()

	entries, err := fsStore.List("")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == "link" {
			t.Error("listed a symlink that leaves the root")
		}
	}
	if _, err := fsStore.ReadText("link"); err == nil {
		t.Error("read a file outside the root through a symlink")
	}
	// saving replaces the link itself with a file inside the root
	_ = fsStore.WriteText("link", "x")
	if b, _ := os.ReadFile(filepath.Join(base, "secret")); string(b) != "secret" {
		t.Error("file outside the root was modified")
	}
	if err := fsStore.Delete(""); err == nil {
		t.Error("deleted the root")
	}
	if err := fsStore.WriteText("a.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	if s, err := fsStore.ReadText("/a.txt"); err != nil || s != "hello" {
		t.Errorf("ReadText = %q, %v", s, err)
	}
	if err := fsStore.Save(".", "../up.txt", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "up.txt")); err != nil {
		t.Error("upload name was not reduced to its base name")
	}
}

// TestPages renders every page through the HTTP handlers, signed in, without a running server.
func TestPages(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "server.properties"), []byte("server-name=Test\nlevel-name=W\ngamemode=survival\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("<script>alert(1)</script>"), 0o644)
	os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2}, 0o644)

	app := newTestApp(t, dir)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()

	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	// signed out: redirect to the login form
	resp, _ := client.Get(srv.URL + "/files")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("unauthenticated status %d", resp.StatusCode)
	}
	resp, _ = client.PostForm(srv.URL+"/login", url.Values{"password": {"wrong"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong password status %d", resp.StatusCode)
	}
	resp, err := client.PostForm(srv.URL+"/login", url.Values{"password": {"secret"}})
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: %v %v", resp.StatusCode, err)
	}
	cookie := resp.Cookies()[0]

	get := func(path string) string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		req.AddCookie(cookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}
	for path, want := range map[string]string{
		"/":                          "stopped",
		"/status":                    "Load average",
		"/console":                   "sse-connect",
		"/gamerules":                 "not running",
		"/files":                     "notes.txt",
		"/files/edit?path=notes.txt": "&lt;script&gt;",
		"/files/edit?path=bin.dat":   "can only be downloaded",
		"/addons":                    "Behavior packs",
	} {
		if body := get(path); !strings.Contains(body, want) {
			t.Errorf("GET %s does not contain %q", path, want)
		}
	}

	// a cross-site form post is refused even with the cookie
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/files/delete", strings.NewReader("path=notes.txt"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookie)
	resp, _ = client.Do(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site delete status %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("file deleted by a cross-site request")
	}
}

func newTestApp(t *testing.T, dir string) *App {
	t.Helper()
	files, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { files.Close() })
	tmpl, err := LoadTemplates()
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(dir)
	return &App{
		cfg:       Config{Addr: ":8080", DataDir: dir, Password: "secret", MaxUploadMB: 10},
		server:    server,
		console:   NewConsole(filepath.Join(dir, "logs", "console.log"), server),
		files:     files,
		addons:    NewAddons(dir, server),
		level:     NewLevelStore(dir),
		worlds:    NewWorlds(dir),
		catalog:   NewExperimentCatalog(server, slog.New(slog.NewTextHandler(io.Discard, nil))),
		updates:   &UpdateChecker{Setting: "LATEST", server: server},
		sessions:  NewSessions(),
		templates: tmpl,
		log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestPackLog(t *testing.T) {
	lines := []Line{
		ParseLine("[2026-12-12 23:00:00:000 WARN] Configured pack (id: old) was not found and was ignored"),
		ParseLine("[2026-12-12 23:10:00:000 INFO] Starting Server"),
		ParseLine("[2026-12-12 23:10:01:000 INFO] Opening level"),
		ParseLine("[2026-12-12 23:10:02:000 WARN] Configured pack (id: a1) was not found and was ignored"),
		ParseLine("[2026-12-12 23:10:03:000 INFO] Pack Stack - [00] DevBP (id: aa, version: 1.0.0) @ development_behavior_packs/devbp"),
	}
	got := packLog(lines)
	if len(got) != 2 || !strings.Contains(got[0].Msg, "a1") || !strings.HasPrefix(got[1].Msg, "Pack Stack") {
		t.Errorf("packLog = %+v", got)
	}
}
