package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type PackKind string

const (
	KindBehavior PackKind = "behavior"
	KindResource PackKind = "resource"
)

const (
	maxExtractBytes = 2 << 30 // 2 GiB of uncompressed content per upload
	maxExtractFiles = 50000
	maxNesting      = 3
)

// Pack is a behavior or resource pack found in a manifest.json.
type Pack struct {
	UUID        string
	Name        string
	Description string
	Version     any // []int or a version string, as written to the world pack files
	Kind        PackKind
	Dir         string // relative to the data directory, empty when the files were not found
	Dev         bool   // in development_*_packs
	Enabled     bool   // listed in the world's pack file
	BetaAPIs    bool   // depends on a beta script module, which needs the "Beta APIs" experiment
}

func (p Pack) VersionText() string {
	switch v := p.Version.(type) {
	case []int:
		parts := make([]string, len(v))
		for i, n := range v {
			parts[i] = strconv.Itoa(n)
		}
		return strings.Join(parts, ".")
	case string:
		return v
	}
	return ""
}

type manifest struct {
	Header struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		UUID        string          `json:"uuid"`
		Version     json.RawMessage `json:"version"`
	} `json:"header"`
	Modules []struct {
		Type string `json:"type"`
	} `json:"modules"`
	Dependencies []struct {
		ModuleName string          `json:"module_name"`
		Version    json.RawMessage `json:"version"`
	} `json:"dependencies"`
}

// Addons installs packs into development_behavior_packs and development_resource_packs and
// enables them in the world's world_behavior_packs.json and world_resource_packs.json.
type Addons struct {
	dataDir string
	server  *Server
	mu      sync.Mutex
}

func NewAddons(dataDir string, server *Server) *Addons {
	return &Addons{dataDir: dataDir, server: server}
}

func devDir(kind PackKind) string {
	if kind == KindResource {
		return "development_resource_packs"
	}
	return "development_behavior_packs"
}

func packDir(kind PackKind) string {
	if kind == KindResource {
		return "resource_packs"
	}
	return "behavior_packs"
}

func (a *Addons) worldFile(kind PackKind) string {
	name := "world_behavior_packs.json"
	if kind == KindResource {
		name = "world_resource_packs.json"
	}
	return filepath.Join(a.dataDir, "worlds", a.server.LevelName(), name)
}

type InstallResult struct {
	Packs    []Pack
	Warnings []string
}

// Install extracts an .mcaddon, .mcpack or .zip and installs and enables every pack in it.
func (a *Addons) Install(archivePath, displayName string) (*InstallResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	tmpBase := filepath.Join(a.dataDir, ".tmp")
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(tmpBase, "addon-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	res := &InstallResult{}
	budget := &extractBudget{bytes: maxExtractBytes, files: maxExtractFiles}
	root := filepath.Join(work, "content")
	if err := extractZipFile(archivePath, root, budget, res); err != nil {
		return nil, err
	}
	if err := expandNested(root, budget, res, 1); err != nil {
		return nil, err
	}

	candidates, err := findPackDirs(root)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, errors.New("no manifest.json found in " + displayName)
	}

	seen := map[string]bool{}
	for _, dir := range candidates {
		p, err := readPack(dir)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped %s: %v", relOr(root, dir), err))
			continue
		}
		key := strings.ToLower(p.UUID)
		if seen[key] {
			res.Warnings = append(res.Warnings, fmt.Sprintf("skipped a second copy of %s", p.Name))
			continue
		}
		seen[key] = true
		if err := a.installPack(dir, p, displayName); err != nil {
			return res, fmt.Errorf("installing %s: %w", p.Name, err)
		}
		if err := a.setEnabled(p, true); err != nil {
			return res, fmt.Errorf("enabling %s: %w", p.Name, err)
		}
		p.Enabled = true
		res.Packs = append(res.Packs, *p)
	}
	if len(res.Packs) == 0 {
		return res, errors.New("the archive contains no behavior or resource packs")
	}
	return res, nil
}

func (a *Addons) installPack(src string, p *Pack, displayName string) error {
	base := filepath.Join(a.dataDir, devDir(p.Kind))
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	// an update of a pack replaces the folder of the older version
	if existing := a.findDevPack(p.Kind, p.UUID); existing != "" {
		if err := os.RemoveAll(filepath.Join(a.dataDir, existing)); err != nil {
			return err
		}
	}
	name := folderName(p.Name)
	if name == "" {
		name = folderName(strings.TrimSuffix(displayName, filepath.Ext(displayName)))
	}
	if name == "" {
		name = "pack"
	}
	target := filepath.Join(base, name)
	for i := 2; exists(target); i++ {
		target = filepath.Join(base, fmt.Sprintf("%s_%d", name, i))
	}
	if err := os.Rename(src, target); err != nil {
		// .tmp is on another filesystem
		if err := copyDir(src, target); err != nil {
			os.RemoveAll(target)
			return err
		}
	}
	p.Dir, _ = filepath.Rel(a.dataDir, target)
	p.Dev = true
	return nil
}

// findDevPack returns the folder of the development pack with that uuid, relative to the data directory.
func (a *Addons) findDevPack(kind PackKind, uuid string) string {
	for _, p := range a.scan(devDir(kind), kind) {
		if strings.EqualFold(p.UUID, uuid) {
			return p.Dir
		}
	}
	return ""
}

// scan reads the manifests of the packs directly below dir.
func (a *Addons) scan(dir string, kind PackKind) []Pack {
	entries, err := os.ReadDir(filepath.Join(a.dataDir, dir))
	if err != nil {
		return nil
	}
	var out []Pack
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p, err := readPack(filepath.Join(a.dataDir, dir, e.Name()))
		if err != nil {
			continue
		}
		p.Kind = kind
		p.Dir = filepath.Join(dir, e.Name())
		p.Dev = strings.HasPrefix(dir, "development_")
		out = append(out, *p)
	}
	return out
}

// List returns the development packs and every pack enabled in the world.
func (a *Addons) List() ([]Pack, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []Pack
	for _, kind := range []PackKind{KindBehavior, KindResource} {
		entries, err := a.readWorldFile(kind)
		if err != nil {
			return nil, err
		}
		enabled := map[string]bool{}
		for _, e := range entries {
			if id, ok := e["pack_id"].(string); ok {
				enabled[strings.ToLower(id)] = true
			}
		}
		listed := map[string]bool{}
		for _, p := range a.scan(devDir(kind), kind) {
			p.Enabled = enabled[strings.ToLower(p.UUID)]
			listed[strings.ToLower(p.UUID)] = true
			out = append(out, p)
		}
		var others map[string]Pack
		for _, e := range entries {
			id, _ := e["pack_id"].(string)
			if id == "" || listed[strings.ToLower(id)] {
				continue
			}
			if others == nil {
				others = map[string]Pack{}
				for _, p := range a.scan(packDir(kind), kind) {
					others[strings.ToLower(p.UUID)] = p
				}
			}
			p, ok := others[strings.ToLower(id)]
			if !ok {
				p = Pack{UUID: id, Name: "Unknown pack", Kind: kind, Version: e["version"]}
				if v, ok := e["version"].([]any); ok {
					p.Version = anyInts(v)
				}
			}
			p.Enabled = true
			listed[strings.ToLower(id)] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// Toggle enables or disables a pack in the world.
func (a *Addons) Toggle(kind PackKind, uuid string, enable bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !enable {
		return a.setEnabled(&Pack{Kind: kind, UUID: uuid}, false)
	}
	for _, dir := range []string{devDir(kind), packDir(kind)} {
		for _, p := range a.scan(dir, kind) {
			if strings.EqualFold(p.UUID, uuid) {
				return a.setEnabled(&p, true)
			}
		}
	}
	return errors.New("pack not found")
}

// Delete removes a development pack and disables it.
func (a *Addons) Delete(kind PackKind, uuid string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	dir := a.findDevPack(kind, uuid)
	if dir == "" {
		return errors.New("only packs in " + devDir(kind) + " can be deleted here")
	}
	if err := a.setEnabled(&Pack{Kind: kind, UUID: uuid}, false); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(a.dataDir, dir))
}

func (a *Addons) readWorldFile(kind PackKind) ([]map[string]any, error) {
	b, err := os.ReadFile(a.worldFile(kind))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	b = StripJSONC(b)
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(a.worldFile(kind)), err)
	}
	return entries, nil
}

// setEnabled adds the pack to the world's pack file, updating the version of an existing entry and
// keeping other keys such as "subpack", or removes it.
func (a *Addons) setEnabled(p *Pack, enable bool) error {
	entries, err := a.readWorldFile(p.Kind)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(entries)+1)
	found := false
	for _, e := range entries {
		id, _ := e["pack_id"].(string)
		if strings.EqualFold(id, p.UUID) {
			if !enable || found {
				continue
			}
			e["version"] = p.Version
			found = true
		}
		out = append(out, e)
	}
	if enable && !found {
		out = append(out, map[string]any{"pack_id": p.UUID, "version": p.Version})
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	file := a.worldFile(p.Kind)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// readPack parses dir/manifest.json.
func readPack(dir string) (*Pack, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(StripJSONC(b), &m); err != nil {
		return nil, fmt.Errorf("invalid manifest.json: %w", err)
	}
	if m.Header.UUID == "" {
		return nil, errors.New("manifest.json has no header.uuid")
	}
	p := &Pack{
		UUID:        m.Header.UUID,
		Name:        stripFormatting(m.Header.Name),
		Description: stripFormatting(m.Header.Description),
		Version:     parseVersion(m.Header.Version),
	}
	for _, mod := range m.Modules {
		switch strings.ToLower(mod.Type) {
		case "data", "script", "javascript", "client_data":
			p.Kind = KindBehavior
		case "resources":
			if p.Kind == "" {
				p.Kind = KindResource
			}
		}
	}
	if p.Kind == "" {
		types := make([]string, 0, len(m.Modules))
		for _, mod := range m.Modules {
			types = append(types, mod.Type)
		}
		return nil, fmt.Errorf("unsupported pack type %q", strings.Join(types, ","))
	}
	if p.Name == "" || p.Name == "pack.name" {
		if n := langValue(filepath.Join(dir, "texts", "en_US.lang"), "pack.name"); n != "" {
			p.Name = stripFormatting(n)
		}
	}
	if p.Description == "pack.description" {
		p.Description = stripFormatting(langValue(filepath.Join(dir, "texts", "en_US.lang"), "pack.description"))
	}
	for _, d := range m.Dependencies {
		if strings.HasPrefix(d.ModuleName, "@minecraft/") && bytes.Contains(d.Version, []byte("beta")) {
			p.BetaAPIs = true
		}
	}
	return p, nil
}

// parseVersion accepts [1,0,0] and "1.0.0" (manifest format 3). Plain x.y.z strings are written to the
// world file as arrays like the game does; other strings, such as "1.0.0-beta", are kept.
func parseVersion(raw json.RawMessage) any {
	var arr []int
	if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
		return arr
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		parts := strings.Split(s, ".")
		ints := make([]int, 0, len(parts))
		for _, part := range parts {
			n, err := strconv.Atoi(part)
			if err != nil {
				return s
			}
			ints = append(ints, n)
		}
		return ints
	}
	return []int{1, 0, 0}
}

func anyInts(v []any) []int {
	out := make([]int, 0, len(v))
	for _, x := range v {
		if f, ok := x.(float64); ok {
			out = append(out, int(f))
		}
	}
	return out
}

var formattingRe = regexp.MustCompile(`§.`)

func stripFormatting(s string) string {
	return strings.TrimSpace(formattingRe.ReplaceAllString(s, ""))
}

func langValue(file, key string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimPrefix(sc.Text(), "\ufeff"), "=")
		if ok && strings.TrimSpace(k) == key {
			// values may end with a tab and a comment
			v, _, _ = strings.Cut(v, "\t#")
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var unsafeNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func folderName(name string) string {
	name = unsafeNameRe.ReplaceAllString(stripFormatting(name), "_")
	name = strings.Trim(name, "._-")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// StripJSONC removes a byte order mark, // and /* */ comments and trailing commas, which appear in
// many hand-written pack manifests and which encoding/json rejects.
func StripJSONC(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(b))
	inString, escaped := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inString {
			out = append(out, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				i++
			}
			i++
		case c == ']' || c == '}':
			// drop a comma that is followed only by whitespace before the closing bracket
			j := len(out) - 1
			for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j--
			}
			if j >= 0 && out[j] == ',' {
				out = append(out[:j], out[j+1:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

type extractBudget struct {
	bytes int64
	files int
}

// extractZipFile extracts an archive into dest, refusing entries that would leave dest.
func extractZipFile(archive, dest string, budget *extractBudget, res *InstallResult) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("%s is not a zip archive: %w", filepath.Base(archive), err)
	}
	defer zr.Close()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(name, "__MACOSX/") || strings.HasSuffix(name, "/.DS_Store") || name == ".DS_Store" {
			continue
		}
		clean := strings.TrimSuffix(name, "/")
		if clean == "" {
			continue
		}
		if strings.HasPrefix(name, "/") || !filepath.IsLocal(filepath.FromSlash(clean)) {
			return fmt.Errorf("unsafe path in archive: %q", f.Name)
		}
		if f.Mode()&fs.ModeSymlink != 0 {
			res.Warnings = append(res.Warnings, "skipped symbolic link "+f.Name)
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(clean))
		if f.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		budget.files--
		if budget.files < 0 {
			return errors.New("the archive contains too many files")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractEntry(f, target, budget); err != nil {
			return err
		}
	}
	return nil
}

func extractEntry(f *zip.File, target string, budget *extractBudget) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	// the sizes in the archive can lie, so the budget is enforced on the bytes actually written
	n, err := io.Copy(out, io.LimitReader(rc, budget.bytes+1))
	cerr := out.Close()
	budget.bytes -= n
	if budget.bytes < 0 {
		return errors.New("the archive is too large when extracted")
	}
	if err != nil {
		return err
	}
	return cerr
}

// expandNested extracts the .mcpack and .zip files that .mcaddon archives contain.
func expandNested(dir string, budget *extractBudget, res *InstallResult, depth int) error {
	var archives []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".mcpack", ".zip", ".mcaddon":
			archives = append(archives, p)
		case ".mcworld", ".mctemplate":
			res.Warnings = append(res.Warnings, "skipped world "+filepath.Base(p)+"; upload worlds with the file manager")
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(archives) > 0 && depth > maxNesting {
		return errors.New("archives are nested too deeply")
	}
	for _, arch := range archives {
		dest := strings.TrimSuffix(arch, filepath.Ext(arch)) + "_extracted"
		for i := 2; exists(dest); i++ {
			dest = fmt.Sprintf("%s_extracted%d", strings.TrimSuffix(arch, filepath.Ext(arch)), i)
		}
		if err := extractZipFile(arch, dest, budget, res); err != nil {
			return err
		}
		if err := os.Remove(arch); err != nil {
			return err
		}
		if err := expandNested(dest, budget, res, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// findPackDirs returns the directories that contain a manifest.json, without looking inside packs.
func findPackDirs(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if exists(filepath.Join(p, "manifest.json")) {
			out = append(out, p)
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(target)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func relOr(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return r
	}
	return p
}
