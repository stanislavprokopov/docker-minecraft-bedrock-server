package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

// A world replaces the current one only while the server is stopped, so an upload for it is unpacked into
// worldImportDir and swapped in by "bds-web prepare-start", which the entry script runs before each start.
const (
	worldImportFile   = ".world-import.json"
	worldImportDir    = ".world-import"
	worldBackupsDir   = "world-backups"
	maxWorldBytes     = 8 << 30 // uncompressed
	maxWorldFiles     = 200000
	maxWorldNameRunes = 64
)

// WorldInfo describes a folder in worlds/.
type WorldInfo struct {
	Folder    string
	LevelName string // LevelName from level.dat, the name shown in the game
	Size      int64
	ModTime   time.Time
	Active    bool
	Valid     bool // has a readable level.dat
}

// WorldImport is an uploaded world waiting to replace a world folder.
type WorldImport struct {
	World     string    `json:"world"`  // folder in worlds/ that is replaced
	Staged    string    `json:"staged"` // folder under worldImportDir, relative to the data directory
	Source    string    `json:"source"` // uploaded file name
	LevelName string    `json:"levelName"`
	QueuedAt  time.Time `json:"queuedAt"`
	Error     string    `json:"error,omitempty"`
}

type Worlds struct {
	dataDir string
	mu      sync.Mutex
}

func NewWorlds(dataDir string) *Worlds {
	return &Worlds{dataDir: dataDir}
}

func (w *Worlds) worldsDir() string { return filepath.Join(w.dataDir, "worlds") }

// List returns the world folders, the active one first.
func (w *Worlds) List(active string) ([]WorldInfo, error) {
	entries, err := os.ReadDir(w.worldsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []WorldInfo
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(w.worldsDir(), e.Name())
		info := WorldInfo{Folder: e.Name(), Active: e.Name() == active}
		if st, err := os.Stat(filepath.Join(dir, "level.dat")); err == nil {
			info.ModTime = st.ModTime()
			if ld, err := readLevelDatFile(filepath.Join(dir, "level.dat")); err == nil {
				info.Valid = true
				if v, ok := ld.Root.Get("LevelName"); ok {
					info.LevelName, _ = v.(string)
				}
			}
		}
		info.Size = dirSize(dir)
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return strings.ToLower(out[i].Folder) < strings.ToLower(out[j].Folder)
	})
	return out, nil
}

func readLevelDatFile(p string) (*nbt.LevelDat, error) {
	st, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxLevelDatBytes {
		return nil, errors.New("level.dat is unexpectedly large")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return nbt.ParseLevelDat(b)
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// CleanWorldName turns a name into a folder name for worlds/, or returns "" if nothing usable is left.
func CleanWorldName(name string) string {
	var b strings.Builder
	n := 0
	skipNext := false
	for _, r := range strings.TrimSpace(name) {
		if n == maxWorldNameRunes {
			break
		}
		if skipNext {
			skipNext = false
			continue
		}
		switch {
		case r == '§': // a formatting code such as §a
			skipNext = true
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			r = '_'
		case unicode.IsControl(r):
			continue
		}
		b.WriteRune(r)
		n++
	}
	s := strings.TrimSpace(strings.TrimLeft(b.String(), "."))
	if s == "" || !filepath.IsLocal(s) {
		return ""
	}
	return s
}

// UnpackedWorld is an uploaded archive extracted to a temporary folder.
type UnpackedWorld struct {
	Dir       string // folder that holds level.dat
	work      string
	LevelName string
	FileName  string // levelname.txt, if any
	Warnings  []string
}

func (u *UnpackedWorld) Cleanup() { os.RemoveAll(u.work) }

// SuggestedName is the folder name to use when the user gives none.
func (u *UnpackedWorld) SuggestedName(upload string) string {
	for _, n := range []string{u.FileName, u.LevelName, strings.TrimSuffix(upload, filepath.Ext(upload))} {
		if c := CleanWorldName(n); c != "" {
			return c
		}
	}
	return "Imported world"
}

// Unpack extracts an uploaded .mcworld or .zip and finds the world in it.
func (w *Worlds) Unpack(archive, upload string) (*UnpackedWorld, error) {
	tmpBase := filepath.Join(w.dataDir, ".tmp")
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(tmpBase, "world-")
	if err != nil {
		return nil, err
	}
	u := &UnpackedWorld{work: work}
	res := &InstallResult{}
	root := filepath.Join(work, "content")
	if err := extractZipFile(archive, root, &extractBudget{bytes: maxWorldBytes, files: maxWorldFiles}, res); err != nil {
		u.Cleanup()
		return nil, err
	}
	u.Warnings = res.Warnings

	var found []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != root {
			rel, _ := filepath.Rel(root, p)
			if strings.Count(rel, string(filepath.Separator)) >= 3 || d.Name() == "db" {
				return filepath.SkipDir
			}
		}
		if d.Type().IsRegular() && d.Name() == "level.dat" {
			found = append(found, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		u.Cleanup()
		return nil, err
	}
	switch len(found) {
	case 0:
		u.Cleanup()
		return nil, fmt.Errorf("%s does not contain a world: no level.dat found", upload)
	case 1:
	default:
		u.Cleanup()
		return nil, fmt.Errorf("%s contains %d worlds; upload one world at a time", upload, len(found))
	}
	u.Dir = found[0]
	ld, err := readLevelDatFile(filepath.Join(u.Dir, "level.dat"))
	if err != nil {
		u.Cleanup()
		return nil, fmt.Errorf("the level.dat in %s cannot be read: %w", upload, err)
	}
	if v, ok := ld.Root.Get("LevelName"); ok {
		u.LevelName, _ = v.(string)
	}
	if b, err := os.ReadFile(filepath.Join(u.Dir, "levelname.txt")); err == nil {
		u.FileName = strings.TrimSpace(string(b))
	}
	if st, err := os.Stat(filepath.Join(u.Dir, "db")); err != nil || !st.IsDir() {
		u.Warnings = append(u.Warnings, "the world has no db folder, so the server will generate its terrain anew")
	}
	return u, nil
}

// AddNew moves an unpacked world into worlds/<name>.
func (w *Worlds) AddNew(u *UnpackedWorld, name string) (string, error) {
	folder := CleanWorldName(name)
	if folder == "" {
		return "", fmt.Errorf("%q cannot be used as a world folder name", name)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	dest := filepath.Join(w.worldsDir(), folder)
	if _, err := os.Lstat(dest); err == nil {
		return "", fmt.Errorf("a world folder named %q already exists; choose another name", folder)
	}
	if err := os.MkdirAll(w.worldsDir(), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(u.Dir, dest); err != nil {
		return "", err
	}
	return folder, nil
}

func (w *Worlds) importPath() string { return filepath.Join(w.dataDir, worldImportFile) }

// Pending returns the world waiting to replace another one, or nil.
func (w *Worlds) Pending() (*WorldImport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.readPending()
}

func (w *Worlds) readPending() (*WorldImport, error) {
	b, err := os.ReadFile(w.importPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var imp WorldImport
	if err := json.Unmarshal(b, &imp); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", worldImportFile, err)
	}
	return &imp, nil
}

func (w *Worlds) writePending(imp *WorldImport) error {
	b, err := json.MarshalIndent(imp, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(w.importPath(), append(b, '\n'), 0o644)
}

// QueueReplace keeps an unpacked world to replace worlds/<world> at the next start. A world queued earlier
// is dropped.
func (w *Worlds) QueueReplace(u *UnpackedWorld, world, upload string) (*WorldImport, error) {
	if CleanWorldName(world) != world {
		return nil, fmt.Errorf("%q is not a usable world folder name", world)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.cancelLocked(); err != nil {
		return nil, err
	}
	stageBase := filepath.Join(w.dataDir, worldImportDir)
	if err := os.MkdirAll(stageBase, 0o755); err != nil {
		return nil, err
	}
	staged := filepath.Join(stageBase, time.Now().Format("20060102-150405.000000000"))
	if err := os.Rename(u.Dir, staged); err != nil {
		return nil, err
	}
	rel, _ := filepath.Rel(w.dataDir, staged)
	imp := &WorldImport{World: world, Staged: filepath.ToSlash(rel), Source: upload, LevelName: u.LevelName, QueuedAt: time.Now()}
	if err := w.writePending(imp); err != nil {
		os.RemoveAll(staged)
		return nil, err
	}
	return imp, nil
}

// CancelReplace drops the queued world.
func (w *Worlds) CancelReplace() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cancelLocked()
}

func (w *Worlds) cancelLocked() error {
	if err := os.RemoveAll(filepath.Join(w.dataDir, worldImportDir)); err != nil {
		return err
	}
	if err := os.Remove(w.importPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ApplyPending swaps the queued world in; the server must be stopped. The replaced world is moved to
// world-backups/<world>-<time>. It returns the import that was applied, or nil when none was queued.
func (w *Worlds) ApplyPending() (*WorldImport, string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	imp, err := w.readPending()
	if err != nil || imp == nil {
		return nil, "", err
	}
	backup, err := w.swap(imp)
	if err != nil {
		imp.Error = err.Error()
		_ = w.writePending(imp)
		return imp, "", err
	}
	if err := w.cancelLocked(); err != nil {
		return imp, backup, err
	}
	return imp, backup, nil
}

func (w *Worlds) swap(imp *WorldImport) (string, error) {
	if CleanWorldName(imp.World) != imp.World {
		return "", fmt.Errorf("%q is not a usable world folder name", imp.World)
	}
	staged := filepath.Join(w.dataDir, filepath.FromSlash(imp.Staged))
	if rel, err := filepath.Rel(filepath.Join(w.dataDir, worldImportDir), staged); err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("the queued world is not in " + worldImportDir)
	}
	if _, err := os.Stat(filepath.Join(staged, "level.dat")); err != nil {
		return "", fmt.Errorf("the queued world is missing: %w", err)
	}
	dest := filepath.Join(w.worldsDir(), imp.World)
	backup := ""
	if _, err := os.Lstat(dest); err == nil {
		backupBase := filepath.Join(w.dataDir, worldBackupsDir)
		if err := os.MkdirAll(backupBase, 0o755); err != nil {
			return "", err
		}
		backup = filepath.Join(backupBase, imp.World+"-"+time.Now().Format("20060102-150405"))
		if err := os.Rename(dest, backup); err != nil {
			return "", fmt.Errorf("moving the current world away: %w", err)
		}
	} else if err := os.MkdirAll(w.worldsDir(), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(staged, dest); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dest)
		}
		return "", err
	}
	return backup, nil
}

// Delete removes a world folder that the server does not use.
func (w *Worlds) Delete(folder, active string) error {
	if CleanWorldName(folder) != folder {
		return fmt.Errorf("%q is not a world folder", folder)
	}
	if folder == active {
		return errors.New("the server uses this world; it cannot be deleted")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	dir := filepath.Join(w.worldsDir(), folder)
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("there is no world folder %q", folder)
	}
	return os.RemoveAll(dir)
}
