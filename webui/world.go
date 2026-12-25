package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

// worldData holds what the experiments page and its partial show.
func (a *App) worldData() map[string]any {
	world := a.server.LevelName()
	data := map[string]any{"Title": "World", "Page": "world", "World": world, "Running": a.server.PID() != 0}
	pending, err := a.level.Pending()
	if err != nil {
		data["Error"] = err.Error()
		pending = &PendingEdits{}
	}
	if pending.World != "" && pending.World != world {
		data["OtherWorld"] = pending.World
	}
	data["Pending"] = pending
	ld, info, err := a.level.Load(world)
	if err != nil {
		data["LoadError"] = err.Error()
		return data
	}
	if pending.World != world {
		pending = &PendingEdits{}
	}
	catalog, scanned := a.catalog.List()
	all := Experiments(ld.Root, pending, catalog)
	var current, old []Experiment
	for _, e := range all {
		e.Missing = scanned && !e.Known
		if e.Old {
			old = append(old, e)
		} else {
			current = append(current, e)
		}
	}
	data["Experiments"] = current
	data["OldExperiments"] = old
	data["OldOn"] = slices.ContainsFunc(old, Experiment.On)
	data["Scanned"] = scanned
	data["Version"] = a.server.Version()
	data["ModTime"] = info.ModTime()
	return data
}

func (a *App) handleWorld(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "world", a.worldData())
}

func (a *App) worldPanel(w http.ResponseWriter, err error) {
	data := a.worldData()
	if err != nil {
		data["Error"] = err.Error()
	}
	a.partial(w, "world-panel", data)
}

func (a *App) handleSetExperiment(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PostFormValue("key"))
	on := r.PostFormValue("enable") == "true"
	edits, err := ExperimentEdits(key, on)
	if err == nil {
		err = a.level.Queue(a.server.LevelName(), edits...)
	}
	if err == nil {
		a.log.Info("experiment change queued from web UI", "experiment", key, "on", on, "remote", r.RemoteAddr)
	}
	a.worldPanel(w, err)
}

func (a *App) handleDiscardEdits(w http.ResponseWriter, r *http.Request) {
	if err := a.level.Discard(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.log.Info("queued level.dat changes discarded from web UI", "remote", r.RemoteAddr)
	back := "/world"
	if r.PostFormValue("back") == "/world/leveldat" {
		back = "/world/leveldat"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handlePendingEdits returns the box of queued changes; pages reload it after a change.
func (a *App) handlePendingEdits(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"Page": "world", "World": a.server.LevelName(), "Running": a.server.PID() != 0}
	pending, err := a.level.Pending()
	if err != nil {
		pending = &PendingEdits{Error: err.Error()}
	}
	data["Pending"] = pending
	if strings.Contains(r.Header.Get("HX-Current-URL"), "/world/leveldat") {
		data["Page"] = "leveldat"
	}
	a.partial(w, "pending-edits", data)
}

// ---- level.dat viewer ----

func (a *App) handleLevelDat(w http.ResponseWriter, r *http.Request) {
	world := a.server.LevelName()
	data := map[string]any{"Title": "level.dat", "World": world, "Running": a.server.PID() != 0}
	pending, err := a.level.Pending()
	if err != nil {
		data["Error"] = err.Error()
		pending = &PendingEdits{}
	}
	data["Pending"] = pending
	if pending.World != world {
		pending = &PendingEdits{}
	}
	ld, info, err := a.level.Load(world)
	if err != nil {
		data["LoadError"] = err.Error()
	} else {
		data["Nodes"] = BuildNBTTree(ld.Root, pending)
		data["StorageVersion"] = ld.StorageVersion
		data["Size"] = info.Size()
		data["ModTime"] = info.ModTime()
		data["FilePath"] = path.Join("worlds", world, "level.dat")
	}
	a.render(w, r, "leveldat", data)
}

// handleSetLevelValue queues a change of one value and returns its row again.
func (a *App) handleSetLevelValue(w http.ResponseWriter, r *http.Request) {
	world := a.server.LevelName()
	p, err := ParseEditPath(r.PostFormValue("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	value := r.PostFormValue("value")
	ld, _, err := a.level.Load(world)
	if err != nil {
		a.partial(w, "message", map[string]any{"Error": err.Error()})
		return
	}
	cur, ok := lookup(ld.Root, p)
	if !ok {
		a.partial(w, "message", map[string]any{"Error": "level.dat no longer has this value; reload the page"})
		return
	}
	t := nbt.TagOf(cur)
	name := p[len(p)-1]
	if _, inList := parentOf(ld.Root, p).(*nbt.List); inList {
		name = "[" + name + "]"
	}
	node := buildNode(name, cur, p, nil)
	err = a.level.Queue(world, LevelEdit{Path: p, Type: t.String(), Value: value})
	if err != nil {
		a.partial(w, "nbt-value", map[string]any{"Node": node, "Error": err.Error()})
		return
	}
	w.Header().Set("HX-Trigger", "levelEditsChanged")
	a.log.Info("level.dat change queued from web UI", "path", strings.Join(p, "/"), "value", value, "remote", r.RemoteAddr)
	pending, _ := a.level.Pending()
	a.partial(w, "nbt-value", map[string]any{"Node": buildNode(name, cur, p, pendingMap(pending))})
}

func pendingMap(p *PendingEdits) map[string]string {
	m := map[string]string{}
	if p != nil {
		for _, e := range p.Edits {
			m[e.Key()] = e.Value
		}
	}
	return m
}

func parentOf(root *nbt.Compound, p []string) any {
	v, _ := lookup(root, p[:len(p)-1])
	return v
}

// ---- restart ----

// handleRestart stops the server and lets the entry script start it again, which also applies queued
// level.dat changes and loads changed packs.
func (a *App) handleRestart(w http.ResponseWriter, r *http.Request) {
	if err := a.stopFor(restartServer); err != nil {
		a.partial(w, "message", map[string]any{"Error": err.Error()})
		return
	}
	a.log.Info("server restart requested from web UI", "remote", r.RemoteAddr)
	a.partial(w, "message", map[string]any{"Text": "Restarting: the server saves the world, stops and starts again."})
}

// handleUpdate stops the server and lets the entry script run the container setup again, which downloads
// the newest version. It is offered only when VERSION is LATEST or PREVIEW, since otherwise the setup would
// install the same version again.
func (a *App) handleUpdate(w http.ResponseWriter, r *http.Request) {
	st := a.updates.State()
	if !st.Available() || !st.AutoUpdates() {
		a.partial(w, "message", map[string]any{"Error": "no update can be installed from here; reload the page"})
		return
	}
	if err := a.stopFor(restartUpdate); err != nil {
		a.partial(w, "message", map[string]any{"Error": err.Error()})
		return
	}
	a.log.Info("server update requested from web UI", "installed", st.Installed, "latest", st.Latest, "remote", r.RemoteAddr)
	a.partial(w, "message", map[string]any{"Text": "Updating to " + st.Latest + ": the server saves the world and stops, then the new version is downloaded and started. " +
		"The web UI restarts too, so this page is unavailable for a minute or two and you have to sign in again."})
}

// handleCheckUpdates looks up the newest version now; the dashboard shows the result at its next refresh.
func (a *App) handleCheckUpdates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	a.updates.Check(ctx)
	a.partial(w, "status", a.status(r))
}

// stopFor flags why the server is stopped and sends "stop"; the flag is removed if the server cannot be told,
// so that a later "docker stop" still stops the container.
func (a *App) stopFor(mode string) error {
	if a.server.PID() == 0 {
		return ErrNotRunning
	}
	if err := requestRestart(a.cfg.DataDir, mode); err != nil {
		return err
	}
	if err := a.server.Send("stop"); err != nil {
		cancelRestart(a.cfg.DataDir)
		return fmt.Errorf("stopping the server: %w", err)
	}
	return nil
}

// ---- worlds ----

func (a *App) worldsData(r *http.Request) map[string]any {
	active := a.server.LevelName()
	data := map[string]any{"Title": "Worlds", "Page": "worlds", "World": active, "Running": a.server.PID() != 0,
		"MaxUploadMB": a.cfg.MaxUploadMB, "Flash": r.URL.Query().Get("flash"), "FlashError": r.URL.Query().Get("error")}
	list, err := a.worlds.List(active)
	if err != nil {
		data["Error"] = err.Error()
	}
	data["Worlds"] = list
	imp, err := a.worlds.Pending()
	if err != nil {
		data["Error"] = err.Error()
	}
	data["Import"] = imp
	return data
}

func (a *App) handleWorlds(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, "worlds", a.worldsData(r))
}

func (a *App) worldsRedirect(w http.ResponseWriter, r *http.Request, flash string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", err.Error())
	} else {
		q.Set("flash", flash)
	}
	http.Redirect(w, r, "/world/worlds?"+q.Encode(), http.StatusSeeOther)
}

// handleWorldUpload unpacks an uploaded world and either queues it to replace the current world or adds it
// as a new folder in worlds/.
func (a *App) handleWorldUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, a.cfg.MaxUploadMB<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		a.worldsRedirect(w, r, "", fmt.Errorf("the upload failed: %w", err))
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		a.worldsRedirect(w, r, "", errors.New("choose a world file to upload"))
		return
	}
	defer file.Close()
	upload := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	switch strings.ToLower(filepath.Ext(upload)) {
	case ".mcworld", ".zip":
	default:
		a.worldsRedirect(w, r, "", errors.New("only .mcworld and .zip files can be imported"))
		return
	}

	tmpDir := filepath.Join(a.cfg.DataDir, ".tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}
	tmp, err := os.CreateTemp(tmpDir, "world-upload-*.zip")
	if err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, file)
	tmp.Close()
	if err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}

	u, err := a.worlds.Unpack(tmp.Name(), upload)
	if err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}
	defer u.Cleanup()
	warn := ""
	if len(u.Warnings) > 0 {
		warn = " (" + strings.Join(u.Warnings, "; ") + ")"
	}

	if r.FormValue("mode") == "new" {
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = u.SuggestedName(upload)
		}
		folder, err := a.worlds.AddNew(u, name)
		if err != nil {
			a.worldsRedirect(w, r, "", err)
			return
		}
		a.log.Info("world added from web UI", "file", upload, "folder", folder, "remote", r.RemoteAddr)
		a.worldsRedirect(w, r, fmt.Sprintf("Added the world as worlds/%s. To play it, set LEVEL_NAME to %q and recreate the container.%s", folder, folder, warn), nil)
		return
	}

	active := a.server.LevelName()
	if _, err := a.worlds.QueueReplace(u, active, upload); err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}
	a.log.Info("world replacement queued from web UI", "file", upload, "world", active, "remote", r.RemoteAddr)
	a.worldsRedirect(w, r, fmt.Sprintf("%s is ready to replace the world %q when the server restarts.%s", upload, active, warn), nil)
}

func (a *App) handleWorldImportCancel(w http.ResponseWriter, r *http.Request) {
	err := a.worlds.CancelReplace()
	if err == nil {
		a.log.Info("queued world replacement cancelled from web UI", "remote", r.RemoteAddr)
	}
	a.worldsRedirect(w, r, "The uploaded world was discarded.", err)
}

func (a *App) handleWorldDelete(w http.ResponseWriter, r *http.Request) {
	folder := r.PostFormValue("folder")
	err := a.worlds.Delete(folder, a.server.LevelName())
	if err == nil {
		a.log.Info("world deleted from web UI", "folder", folder, "remote", r.RemoteAddr)
	}
	a.worldsRedirect(w, r, "Deleted the world "+folder+".", err)
}
