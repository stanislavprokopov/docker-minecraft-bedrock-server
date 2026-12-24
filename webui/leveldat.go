package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

// The server keeps level.dat in memory and writes it back when it saves the world, so a change made while it
// runs would be lost. Changes are therefore queued in pendingEditsFile and applied by "bds-web apply-level-edits",
// which the entry script runs before each server start.
const (
	pendingEditsFile = ".level-dat-edits.json"
	restartFlagFile  = ".restart-requested"
	maxLevelDatBytes = 16 << 20
)

// LevelEdit sets one scalar value in level.dat. Path holds compound field names and list indexes.
type LevelEdit struct {
	Path  []string `json:"path"`
	Type  string   `json:"type"`
	Value string   `json:"value"`
}

func (e LevelEdit) Key() string { return strings.Join(e.Path, "\x00") }

func (e LevelEdit) PathText() string { return strings.Join(e.Path, " › ") }

type PendingEdits struct {
	World string      `json:"world"`
	Edits []LevelEdit `json:"edits"`
	// Error is the reason the last attempt to apply the edits failed.
	Error string `json:"error,omitempty"`
}

// LevelStore reads level.dat and keeps the queue of edits.
type LevelStore struct {
	dataDir string
	mu      sync.Mutex
}

func NewLevelStore(dataDir string) *LevelStore {
	return &LevelStore{dataDir: dataDir}
}

// LevelDatPath returns the level.dat of a world. The world name comes from level-name in server.properties,
// so it is checked to be a single folder name.
func (s *LevelStore) LevelDatPath(world string) (string, error) {
	if world == "" || world == "." || world == ".." || strings.ContainsAny(world, `/\`) || !filepath.IsLocal(world) {
		return "", fmt.Errorf("%q is not a usable world folder name", world)
	}
	return filepath.Join(s.dataDir, "worlds", world, "level.dat"), nil
}

func (s *LevelStore) Load(world string) (*nbt.LevelDat, os.FileInfo, error) {
	p, err := s.LevelDatPath(world)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, fmt.Errorf("the world %q has no level.dat yet; the server creates it when it first starts", world)
	} else if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLevelDatBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(b) > maxLevelDatBytes {
		return nil, nil, errors.New("level.dat is unexpectedly large")
	}
	ld, err := nbt.ParseLevelDat(b)
	if err != nil {
		return nil, nil, fmt.Errorf("reading %s: %w", p, err)
	}
	return ld, info, nil
}

func (s *LevelStore) pendingPath() string { return filepath.Join(s.dataDir, pendingEditsFile) }

// Pending returns the queued edits; it returns an empty queue when there are none.
func (s *LevelStore) Pending() (*PendingEdits, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readPending()
}

func (s *LevelStore) readPending() (*PendingEdits, error) {
	b, err := os.ReadFile(s.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return &PendingEdits{}, nil
	} else if err != nil {
		return nil, err
	}
	var p PendingEdits
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", pendingEditsFile, err)
	}
	return &p, nil
}

func (s *LevelStore) writePending(p *PendingEdits) error {
	if len(p.Edits) == 0 {
		err := os.Remove(s.pendingPath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.pendingPath(), append(b, '\n'), 0o644)
}

// Queue adds edits for a world, replacing earlier edits of the same values. Edits that set a value to what
// level.dat already holds are dropped, so switching something on and off again leaves nothing queued.
// Edits queued for another world are discarded.
func (s *LevelStore) Queue(world string, edits ...LevelEdit) error {
	ld, _, err := s.Load(world)
	if err != nil {
		return err
	}
	for _, e := range edits {
		if err := validateEdit(ld.Root, e); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.readPending()
	if err != nil {
		return err
	}
	if p.World != world {
		p = &PendingEdits{World: world}
	}
	p.Error = ""
	for _, e := range edits {
		p.Edits = slices.DeleteFunc(p.Edits, func(old LevelEdit) bool { return old.Key() == e.Key() })
		if !editMatches(ld.Root, e) {
			p.Edits = append(p.Edits, e)
		}
	}
	return s.writePending(p)
}

// Discard drops all queued edits.
func (s *LevelStore) Discard() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writePending(&PendingEdits{})
}

// ApplyPending writes the queued edits to level.dat. It must only run while the server is stopped.
// A copy of the previous file is kept as level.dat.bak. When the world does not exist yet the edits stay queued.
func (s *LevelStore) ApplyPending() (*PendingEdits, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.readPending()
	if err != nil || len(p.Edits) == 0 {
		return p, "", err
	}
	path, err := s.applyTo(p)
	if err != nil {
		p.Error = err.Error()
		_ = s.writePending(p)
		return p, "", err
	}
	if err := s.writePending(&PendingEdits{}); err != nil {
		return p, path, err
	}
	return p, path, nil
}

func (s *LevelStore) applyTo(p *PendingEdits) (string, error) {
	path, err := s.LevelDatPath(p.World)
	if err != nil {
		return "", err
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	ld, err := nbt.ParseLevelDat(orig)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	if err := ApplyEdits(ld.Root, p.Edits); err != nil {
		return "", err
	}
	out, err := ld.Marshal()
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(path+".bak", orig, info.Mode().Perm()); err != nil {
		return "", fmt.Errorf("keeping a copy of level.dat: %w", err)
	}
	return path, writeFileAtomic(path, out, info.Mode().Perm())
}

// ApplyEdits sets each value, creating missing compounds and fields along its path.
func ApplyEdits(root *nbt.Compound, edits []LevelEdit) error {
	for _, e := range edits {
		t, ok := nbt.ParseTag(e.Type)
		if !ok || !t.Scalar() {
			return fmt.Errorf("%s: unsupported type %q", e.PathText(), e.Type)
		}
		v, err := nbt.ParseScalar(t, e.Value)
		if err != nil {
			return fmt.Errorf("%s: %w", e.PathText(), err)
		}
		if err := setPath(root, e.Path, v); err != nil {
			return fmt.Errorf("%s: %w", e.PathText(), err)
		}
	}
	return nil
}

func setPath(root *nbt.Compound, path []string, v any) error {
	if len(path) == 0 {
		return errors.New("empty path")
	}
	var parent any = root
	for i, seg := range path {
		last := i == len(path)-1
		switch c := parent.(type) {
		case *nbt.Compound:
			cur, ok := c.Get(seg)
			if last {
				if ok && nbt.TagOf(cur) != nbt.TagOf(v) {
					return fmt.Errorf("the value is a %s, not a %s", nbt.TagOf(cur), nbt.TagOf(v))
				}
				c.Set(seg, v)
				return nil
			}
			if !ok {
				cur = &nbt.Compound{}
				c.Set(seg, cur)
			}
			parent = cur
		case *nbt.List:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(c.Items) {
				return fmt.Errorf("the list has no item %q", seg)
			}
			if last {
				if c.Elem != nbt.TagOf(v) {
					return fmt.Errorf("the list holds %s values, not %s", c.Elem, nbt.TagOf(v))
				}
				c.Items[idx] = v
				return nil
			}
			parent = c.Items[idx]
		default:
			return fmt.Errorf("%q is inside a %s value", seg, nbt.TagOf(parent))
		}
	}
	return nil
}

// lookup returns the value at a path.
func lookup(root *nbt.Compound, path []string) (any, bool) {
	var cur any = root
	for _, seg := range path {
		switch c := cur.(type) {
		case *nbt.Compound:
			v, ok := c.Get(seg)
			if !ok {
				return nil, false
			}
			cur = v
		case *nbt.List:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(c.Items) {
				return nil, false
			}
			cur = c.Items[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// validateEdit checks an edit against the current file without changing it.
func validateEdit(root *nbt.Compound, e LevelEdit) error {
	if len(e.Path) == 0 || len(e.Path) > 32 {
		return errors.New("invalid path")
	}
	t, ok := nbt.ParseTag(e.Type)
	if !ok || !t.Scalar() {
		return fmt.Errorf("%s: only numbers and text can be changed", e.PathText())
	}
	if _, err := nbt.ParseScalar(t, e.Value); err != nil {
		return fmt.Errorf("%s: %w", e.PathText(), err)
	}
	if cur, ok := lookup(root, e.Path); ok && nbt.TagOf(cur) != t {
		return fmt.Errorf("%s is a %s, not a %s", e.PathText(), nbt.TagOf(cur), t)
	}
	return nil
}

func editMatches(root *nbt.Compound, e LevelEdit) bool {
	cur, ok := lookup(root, e.Path)
	if !ok {
		return false
	}
	t, _ := nbt.ParseTag(e.Type)
	v, err := nbt.ParseScalar(t, e.Value)
	return err == nil && v == cur
}

// writeFileAtomic replaces a file so that a reader never sees it half written.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---- level.dat viewer ----

// NBTNode is one value of level.dat prepared for the viewer.
type NBTNode struct {
	Name     string
	Path     string // JSON array of path segments
	Tag      string
	Value    string // scalars, and a preview of arrays
	Pending  string
	Queued   bool
	Editable bool
	Children []NBTNode
	Count    int
	Hidden   int // children not shown
}

const (
	maxNodeChildren = 500
	maxArrayPreview = 64
)

func BuildNBTTree(root *nbt.Compound, pending *PendingEdits) []NBTNode {
	return compoundNodes(root, nil, pendingMap(pending))
}

func compoundNodes(c *nbt.Compound, path []string, queued map[string]string) []NBTNode {
	nodes := make([]NBTNode, 0, min(len(c.Fields), maxNodeChildren))
	for i, f := range c.Fields {
		if i == maxNodeChildren {
			break
		}
		nodes = append(nodes, buildNode(f.Name, f.Value, append(slices.Clone(path), f.Name), queued))
	}
	return nodes
}

func buildNode(name string, v any, path []string, queued map[string]string) NBTNode {
	pathJSON, _ := json.Marshal(path)
	t := nbt.TagOf(v)
	n := NBTNode{Name: name, Path: string(pathJSON), Tag: t.String()}
	switch x := v.(type) {
	case *nbt.Compound:
		n.Count = len(x.Fields)
		n.Children = compoundNodes(x, path, queued)
		n.Hidden = n.Count - len(n.Children)
	case *nbt.List:
		n.Count = len(x.Items)
		n.Tag = "list of " + x.Elem.String()
		for i, it := range x.Items {
			if i == maxNodeChildren {
				break
			}
			n.Children = append(n.Children, buildNode(fmt.Sprintf("[%d]", i), it, append(slices.Clone(path), strconv.Itoa(i)), queued))
		}
		n.Hidden = n.Count - len(n.Children)
	case []byte:
		n.Count = len(x)
		n.Value = previewArray(x)
	case []int32:
		n.Count = len(x)
		n.Value = previewArray(x)
	case []int64:
		n.Count = len(x)
		n.Value = previewArray(x)
	default:
		n.Value = nbt.FormatScalar(v)
		n.Editable = true
		if p, ok := queued[strings.Join(path, "\x00")]; ok {
			n.Pending, n.Queued = p, true
		}
	}
	return n
}

func previewArray[T any](a []T) string {
	parts := make([]string, 0, min(len(a), maxArrayPreview))
	for i, v := range a {
		if i == maxArrayPreview {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, fmt.Sprint(v))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// ParseEditPath decodes the JSON path that the viewer sends.
func ParseEditPath(s string) ([]string, error) {
	var path []string
	if err := json.Unmarshal([]byte(s), &path); err != nil || len(path) == 0 {
		return nil, errors.New("invalid path")
	}
	return path, nil
}

// Restart modes written to restartFlagFile; bedrock-entry.sh reads the first word.
const (
	restartServer = "restart"
	restartUpdate = "update" // run the container setup again, which downloads a newer server
)

// requestRestart asks the entry script to start the server again after it stops.
func requestRestart(dataDir, mode string) error {
	return os.WriteFile(filepath.Join(dataDir, restartFlagFile), []byte(mode+" "+time.Now().Format(time.RFC3339)+"\n"), 0o644)
}

func cancelRestart(dataDir string) {
	_ = os.Remove(filepath.Join(dataDir, restartFlagFile))
}
