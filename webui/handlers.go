package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ---- dashboard ----

type Status struct {
	State      string // running, starting, stopped
	PID        int
	Ping       *Ping
	Version    string
	ServerName string
	Level      string
	GameMode   string
	Difficulty string
	MaxPlayers string
	Port       string
	UDPPorts   string
	Transport  string
	AllowList  string
	OnlineMode string
	Proc       *ProcStats
	Sys        SystemStats
	Players    []Player
	Addresses  []string
	MDNS       []string
	UPnP       []string
	WebPort    string
	Update     UpdateState
	CheckedAt  time.Time
}

func (a *App) status(r *http.Request) Status {
	props := a.server.Properties()
	st := Status{
		PID:        a.server.PID(),
		Version:    a.server.Version(),
		ServerName: props["server-name"],
		Level:      a.server.LevelName(),
		GameMode:   props["gamemode"],
		Difficulty: props["difficulty"],
		MaxPlayers: props["max-players"],
		Port:       orDefault(props["server-port"], "19132"),
		UDPPorts:   props["server-udp-ports"],
		Transport:  orDefault(props["transport"], "nethernet"),
		AllowList:  props["allow-list"],
		OnlineMode: props["online-mode"],
		Sys:        ReadSystemStats(),
		Players:    a.console.Players(),
		Addresses:  Addresses(),
		MDNS:       MDNSNames(a.cfg.DataDir),
		UPnP:       UPnPForwards(a.cfg.DataDir),
		WebPort:    strings.TrimPrefix(a.cfg.Addr[strings.LastIndex(a.cfg.Addr, ":"):], ":"),
		Update:     a.updates.State(),
		CheckedAt:  time.Now(),
	}
	st.State = "stopped"
	if st.PID != 0 {
		st.State = "starting"
		st.Proc, _ = a.server.Stats(st.PID)
		if p, err := a.server.Ping(r.Context(), st.Port); err == nil {
			st.State = "running"
			st.Ping = p
			st.GameMode = GameModeName(p.GameType)
			if p.Version != "" {
				st.Version = p.Version
			}
		}
	}
	return st
}

func (a *App) handleDashboard(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "dashboard", map[string]any{"Title": "Dashboard", "Status": a.status(r)})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	a.partial(w, "status", a.status(r))
}

// ---- console ----

func (a *App) handleConsole(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "console", map[string]any{
		"Title":        "Console",
		"Lines":        a.console.Lines(300),
		"QuickActions": quickActions,
	})
}

type QuickAction struct {
	Label   string
	Command string
}

var quickActions = []QuickAction{
	{"List players", "list"},
	{"Day", "time set day"},
	{"Night", "time set night"},
	{"Clear weather", "weather clear"},
	{"Rain", "weather rain"},
	{"Peaceful", "difficulty peaceful"},
	{"Easy", "difficulty easy"},
	{"Normal", "difficulty normal"},
	{"Hard", "difficulty hard"},
	{"Reload scripts", "reload"},
}

// handleConsoleStream sends new console lines as server-sent events for the htmx SSE extension.
func (a *App) handleConsoleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := a.console.Subscribe()
	defer a.console.Unsubscribe(ch)
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprint(w, ": keep-alive\n\n")
			flusher.Flush()
		case l := <-ch:
			html, err := a.partialString("line", l)
			if err != nil {
				return
			}
			// an SSE data field must not contain newlines
			fmt.Fprintf(w, "event: line\ndata: %s\n\n", strings.ReplaceAll(html, "\n", ""))
			flusher.Flush()
		}
	}
}

func (a *App) handleCommand(w http.ResponseWriter, r *http.Request) {
	cmd := r.PostFormValue("command")
	data := map[string]any{"Command": cmd}
	lines, err := a.console.Exec(r.Context(), cmd, 3*time.Second)
	if err != nil {
		data["Error"] = err.Error()
	} else {
		data["Response"] = lines
		data["Sent"] = true
		a.log.Info("console command from web UI", "command", cmd, "remote", r.RemoteAddr)
	}
	a.partial(w, "command-form", data)
}

// ---- game rules ----

func (a *App) handleGameRules(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Title": "Game rules"}
	lines, err := a.console.Exec(r.Context(), "gamerule", 3*time.Second)
	if err != nil {
		data["Error"] = err.Error()
	} else if rules := ParseGameRules(lines); rules == nil {
		data["Error"] = "the server did not list its game rules; it may still be starting"
	} else {
		data["Rules"] = rules
	}
	a.render(w, r, "gamerules", data)
}

func (a *App) handleSetGameRule(w http.ResponseWriter, r *http.Request) {
	name, value := r.PostFormValue("name"), strings.TrimSpace(r.PostFormValue("value"))
	if !ruleNameRe.MatchString(name) || !ruleValueRe.MatchString(value) {
		a.partial(w, "message", map[string]any{"Error": "invalid game rule or value"})
		return
	}
	lines, err := a.console.Exec(r.Context(), "gamerule "+name+" "+value, 3*time.Second)
	if err != nil {
		a.partial(w, "message", map[string]any{"Error": err.Error()})
		return
	}
	a.log.Info("game rule changed from web UI", "rule", name, "value", value, "remote", r.RemoteAddr)
	a.partial(w, "message", responseMessage(lines))
}

// responseMessage turns command output into a message for the page.
func responseMessage(lines []Line) map[string]any {
	if len(lines) == 0 {
		return map[string]any{"Text": "Sent; the server printed nothing"}
	}
	for _, l := range lines {
		if l.Level == "ERROR" {
			return map[string]any{"Error": l.Msg}
		}
	}
	return map[string]any{"Text": lines[0].Msg}
}

// ---- files ----

func (a *App) handleFiles(w http.ResponseWriter, r *http.Request) {
	p, err := Clean(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if info, err := a.files.Stat(p); err == nil && !info.IsDir() {
		http.Redirect(w, r, "/files/edit?path="+url.QueryEscape(p), http.StatusSeeOther)
		return
	}
	data := map[string]any{
		"Title":       "Files",
		"Path":        p,
		"Breadcrumbs": Breadcrumbs(p),
		"MaxUploadMB": a.cfg.MaxUploadMB,
		"Flash":       r.URL.Query().Get("flash"),
		"FlashError":  r.URL.Query().Get("error"),
	}
	if p != "." {
		data["Parent"] = path.Dir(p)
	}
	entries, err := a.files.List(p)
	if err != nil {
		data["FlashError"] = err.Error()
	}
	data["Entries"] = entries
	a.render(w, r, "files", data)
}

func (a *App) handleEditFile(w http.ResponseWriter, r *http.Request) {
	p, err := Clean(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data := map[string]any{"Title": path.Base(p), "Path": p, "Breadcrumbs": Breadcrumbs(p), "Dir": path.Dir(p)}
	info, err := a.files.Stat(p)
	if err != nil {
		data["Error"] = err.Error()
	} else {
		data["Size"] = info.Size()
		data["ModTime"] = info.ModTime()
		content, err := a.files.ReadText(p)
		if errors.Is(err, ErrNotText) {
			data["Binary"] = true
		} else if err != nil {
			data["Error"] = err.Error()
		} else {
			data["Content"] = content
			data["Editable"] = true
		}
	}
	a.render(w, r, "edit", data)
}

func (a *App) handleSaveFile(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxEditBytes*2)
	p := r.PostFormValue("path")
	content := strings.ReplaceAll(r.PostFormValue("content"), "\r\n", "\n")
	if err := a.files.WriteText(p, content); err != nil {
		a.partial(w, "message", map[string]any{"Error": err.Error()})
		return
	}
	a.log.Info("file saved from web UI", "path", p, "remote", r.RemoteAddr)
	a.partial(w, "message", map[string]any{"Text": "Saved at " + time.Now().Format("15:04:05")})
}

func (a *App) filesRedirect(w http.ResponseWriter, r *http.Request, dir, flash string, err error) {
	q := url.Values{"path": {dir}}
	if err != nil {
		q.Set("error", err.Error())
	} else if flash != "" {
		q.Set("flash", flash)
	}
	http.Redirect(w, r, "/files?"+q.Encode(), http.StatusSeeOther)
}

func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxUploadMB<<20)
	dir := r.URL.Query().Get("path")
	mr, err := r.MultipartReader()
	if err != nil {
		a.filesRedirect(w, r, dir, "", err)
		return
	}
	var names []string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			a.filesRedirect(w, r, dir, "", err)
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			continue
		}
		if err := a.files.Save(dir, part.FileName(), part); err != nil {
			a.filesRedirect(w, r, dir, "", fmt.Errorf("%s: %w", part.FileName(), err))
			return
		}
		names = append(names, part.FileName())
	}
	a.log.Info("files uploaded from web UI", "dir", dir, "files", names, "remote", r.RemoteAddr)
	a.filesRedirect(w, r, dir, fmt.Sprintf("Uploaded %d file(s)", len(names)), nil)
}

func (a *App) handleMkdir(w http.ResponseWriter, r *http.Request) {
	dir := r.PostFormValue("path")
	err := a.files.Mkdir(dir, strings.TrimSpace(r.PostFormValue("name")))
	a.filesRedirect(w, r, dir, "Folder created", err)
}

func (a *App) handleDelete(w http.ResponseWriter, r *http.Request) {
	p, err := Clean(r.PostFormValue("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err = a.files.Delete(p)
	if err == nil {
		a.log.Info("deleted from web UI", "path", p, "remote", r.RemoteAddr)
	}
	a.filesRedirect(w, r, path.Dir(p), "Deleted "+path.Base(p), err)
}

func (a *App) handleDownload(w http.ResponseWriter, r *http.Request) {
	f, info, err := a.files.Open(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", info.Name()))
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// ---- add-ons ----

func (a *App) addonsData(r *http.Request) map[string]any {
	data := map[string]any{"Title": "Add-ons", "Level": a.server.LevelName(), "MaxUploadMB": a.cfg.MaxUploadMB}
	packs, err := a.addons.List()
	if err != nil {
		data["Error"] = err.Error()
	}
	data["Packs"] = packs
	data["PackLog"] = packLog(a.console.Lines(consoleBacklog))
	return data
}

// packLog picks the messages about packs that the server printed when it last started,
// such as "Pack Stack - [00] ..." and "Configured pack ... was not found and was ignored".
func packLog(lines []Line) []Line {
	var out []Line
	for _, l := range lines {
		if l.Msg == "Starting Server" {
			out = out[:0]
			continue
		}
		msg := strings.ToLower(l.Msg)
		if strings.HasPrefix(l.Msg, "Pack Stack") ||
			((l.Level == "WARN" || l.Level == "ERROR") && strings.Contains(msg, "pack")) {
			out = append(out, l)
		}
	}
	return out
}

func (a *App) handleAddons(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "addons", a.addonsData(r))
}

func (a *App) handleAddonUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxUploadMB<<20)
	results, err := a.receiveAddons(r)
	data := a.addonsData(r)
	data["Results"] = results
	if err != nil {
		data["Error"] = err.Error()
	}
	w.Header().Set("HX-Push-Url", "/addons")
	a.render(w, r, "addons", data)
}

type UploadResult struct {
	File     string
	Packs    []Pack
	Warnings []string
	Error    string
}

// receiveAddons stores each uploaded archive in a temporary file and installs it.
func (a *App) receiveAddons(r *http.Request) ([]UploadResult, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	tmpDir := filepath.Join(a.cfg.DataDir, ".tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return nil, err
	}
	var results []UploadResult
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return results, err
		}
		if part.FormName() != "files" || part.FileName() == "" {
			continue
		}
		name := filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
		res := UploadResult{File: name}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".mcaddon", ".mcpack", ".zip":
		default:
			res.Error = "only .mcaddon, .mcpack and .zip files can be installed"
			results = append(results, res)
			continue
		}
		tmp, err := os.CreateTemp(tmpDir, "upload-*.zip")
		if err != nil {
			return results, err
		}
		_, err = io.Copy(tmp, part)
		tmp.Close()
		if err != nil {
			os.Remove(tmp.Name())
			return results, err
		}
		installed, err := a.addons.Install(tmp.Name(), name)
		os.Remove(tmp.Name())
		if installed != nil {
			res.Packs, res.Warnings = installed.Packs, installed.Warnings
		}
		if err != nil {
			res.Error = err.Error()
		} else {
			a.log.Info("add-on installed from web UI", "file", name, "packs", len(res.Packs), "remote", r.RemoteAddr)
		}
		results = append(results, res)
	}
	return results, nil
}

func (a *App) handleAddonToggle(w http.ResponseWriter, r *http.Request) {
	kind := PackKind(r.PostFormValue("kind"))
	err := a.addons.Toggle(kind, r.PostFormValue("uuid"), r.PostFormValue("enable") == "true")
	data := a.addonsData(r)
	if err != nil {
		data["Error"] = err.Error()
	} else {
		data["Changed"] = true
	}
	a.partial(w, "packs", data)
}

func (a *App) handleAddonDelete(w http.ResponseWriter, r *http.Request) {
	kind := PackKind(r.PostFormValue("kind"))
	err := a.addons.Delete(kind, r.PostFormValue("uuid"))
	data := a.addonsData(r)
	if err != nil {
		data["Error"] = err.Error()
	} else {
		data["Changed"] = true
		a.log.Info("add-on deleted from web UI", "uuid", r.PostFormValue("uuid"), "remote", r.RemoteAddr)
	}
	a.partial(w, "packs", data)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
