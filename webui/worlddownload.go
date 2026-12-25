package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A running server keeps writing to its world, so a copy taken without asking it first can be torn. BDS has
// commands for this: "save hold" finishes pending writes and pauses saving, "save query" reports when the
// files are ready and lists them with the length that belongs to the saved state (the files may grow past
// it), and "save resume" lets the server save again. The download copies those bytes to a snapshot, resumes
// saving right away, and then zips the snapshot, so the hold does not last as long as a slow download.
const (
	saveReadyMsg    = "Data saved. Files are now ready to be copied."
	saveHoldTimeout = 60 * time.Second
)

// worldFile is a file of a world, relative to the world folder with forward slashes, and how many bytes to
// copy.
type worldFile struct {
	Rel  string
	Size int64
}

// holdMu makes sure that only one download holds saving at a time; a second "save resume" would end the
// first one's hold.
var holdMu sync.Mutex

// parseSaveQuery finds the answer to "save query" in console lines. It returns the files of the world
// folder, or ok false when the server is not ready yet.
func parseSaveQuery(lines []Line, world string) (files []worldFile, ok bool, err error) {
	for i, l := range lines {
		idx := strings.Index(l.Msg, saveReadyMsg)
		if idx < 0 {
			continue
		}
		// the list is on the next line; accept it on the same line too
		list := strings.TrimSpace(l.Msg[idx+len(saveReadyMsg):])
		if list == "" && i+1 < len(lines) {
			list = strings.TrimSpace(lines[i+1].Msg)
		}
		files, err := parseSaveList(list, world)
		return files, err == nil, err
	}
	return nil, false, nil
}

// parseSaveList parses "<world>/db/CURRENT:16, <world>/level.dat:2345, ...". Every entry starts with the world
// folder, which is how the entries are told apart even when a name contains ", ".
func parseSaveList(list, world string) ([]worldFile, error) {
	prefix := world + "/"
	if !strings.HasPrefix(list, prefix) {
		return nil, fmt.Errorf("unexpected answer to save query: %.200q", list)
	}
	var out []worldFile
	for _, e := range strings.Split(strings.TrimPrefix(list, prefix), ", "+prefix) {
		colon := strings.LastIndexByte(e, ':')
		if colon < 0 {
			return nil, fmt.Errorf("unexpected file in the answer to save query: %q", e)
		}
		rel, sizeText := e[:colon], e[colon+1:]
		size, err := strconv.ParseInt(sizeText, 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("unexpected file length in the answer to save query: %q", e)
		}
		if !filepath.IsLocal(filepath.FromSlash(rel)) || strings.Contains(rel, "\\") {
			return nil, fmt.Errorf("save query names a file outside the world: %q", rel)
		}
		out = append(out, worldFile{Rel: rel, Size: size})
	}
	return out, nil
}

// listWorldFiles lists the regular files of a world folder with their current sizes.
func listWorldFiles(dir string) ([]worldFile, error) {
	var out []worldFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil // directories are implied by the file names; links are left out
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, worldFile{Rel: filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	return out, err
}

// openWorldFile opens a file of a world without following links out of it.
func openWorldFile(dir, rel string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("%s is not a regular file", rel)
	}
	return f, info, nil
}

// snapshotWorld copies the listed bytes of each file into dst.
func snapshotWorld(dir, dst string, files []worldFile) error {
	for _, wf := range files {
		if err := copyWorldFile(dir, dst, wf); err != nil {
			return err
		}
	}
	return nil
}

func copyWorldFile(dir, dst string, wf worldFile) error {
	src, info, err := openWorldFile(dir, wf.Rel)
	if err != nil {
		return err
	}
	defer src.Close()
	target := filepath.Join(dst, filepath.FromSlash(wf.Rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(out, src, wf.Size); err != nil {
		out.Close()
		return fmt.Errorf("copying %s: %w", wf.Rel, err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}

// writeMcworld writes the world folder as an .mcworld, which is a zip with the world's files at its root.
func writeMcworld(w io.Writer, dir string, files []worldFile) error {
	zw := zip.NewWriter(w)
	for _, wf := range files {
		if err := addWorldFile(zw, dir, wf); err != nil {
			return err
		}
	}
	return zw.Close()
}

func addWorldFile(zw *zip.Writer, dir string, wf worldFile) error {
	f, info, err := openWorldFile(dir, wf.Rel)
	if err != nil {
		return err
	}
	defer f.Close()
	fw, err := zw.CreateHeader(&zip.FileHeader{Name: wf.Rel, Method: zip.Deflate, Modified: info.ModTime()})
	if err != nil {
		return err
	}
	if _, err := io.CopyN(fw, f, wf.Size); err != nil {
		return fmt.Errorf("adding %s: %w", wf.Rel, err)
	}
	return nil
}

// holdAndSnapshot asks the running server to pause saving, copies the saved state of the world into a new
// folder under .tmp, and lets the server save again. The caller removes the returned folder.
func (a *App) holdAndSnapshot(ctx context.Context, world, dir string) (string, error) {
	holdMu.Lock()
	defer holdMu.Unlock()
	if _, err := a.console.Exec(ctx, "save hold", 2*time.Second); err != nil {
		return "", fmt.Errorf("save hold: %w", err)
	}
	defer func() {
		// resume even when the request was cancelled
		if err := a.server.Send("save resume"); err != nil {
			a.log.Error("save resume failed after a world download; run \"save resume\" in the console", "err", err)
		}
	}()

	deadline := time.Now().Add(saveHoldTimeout)
	var files []worldFile
	for {
		lines, err := a.console.Exec(ctx, "save query", 2*time.Second)
		if err != nil {
			return "", fmt.Errorf("save query: %w", err)
		}
		f, ok, err := parseSaveQuery(lines, world)
		if err != nil {
			return "", err
		}
		if ok {
			files = f
			break
		}
		if time.Now().After(deadline) {
			return "", errors.New("the server did not get the world ready for copying in time")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}

	tmpBase := filepath.Join(a.cfg.DataDir, ".tmp")
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		return "", err
	}
	snap, err := os.MkdirTemp(tmpBase, "world-download-")
	if err != nil {
		return "", err
	}
	if err := snapshotWorld(dir, snap, files); err != nil {
		os.RemoveAll(snap)
		return "", err
	}
	return snap, nil
}

// handleWorldDownload sends a world folder as <folder>.mcworld. The world the server is playing is copied
// with save hold, see above; other worlds, or every world while the server is stopped, are zipped as they are.
func (a *App) handleWorldDownload(w http.ResponseWriter, r *http.Request) {
	folder := r.URL.Query().Get("folder")
	if folder == "" || CleanWorldName(folder) != folder {
		a.worldsRedirect(w, r, "", fmt.Errorf("%q is not a world folder", folder))
		return
	}
	dir := filepath.Join(a.cfg.DataDir, "worlds", folder)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		a.worldsRedirect(w, r, "", fmt.Errorf("there is no world folder %q", folder))
		return
	}

	src := dir
	if folder == a.server.LevelName() && a.server.PID() != 0 {
		snap, err := a.holdAndSnapshot(r.Context(), folder, dir)
		if err != nil {
			a.worldsRedirect(w, r, "", fmt.Errorf("could not copy the running world: %w", err))
			return
		}
		defer os.RemoveAll(snap)
		src = snap
	}
	files, err := listWorldFiles(src)
	if err != nil {
		a.worldsRedirect(w, r, "", err)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": folder + ".mcworld"}))
	w.Header().Set("Cache-Control", "no-store")
	if err := writeMcworld(w, src, files); err != nil {
		// the headers are sent; the browser sees a broken download
		a.log.Error("world download failed", "world", folder, "err", err)
		return
	}
	a.log.Info("world downloaded from web UI", "world", folder, "remote", r.RemoteAddr)
}
