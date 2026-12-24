package main

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

// Experiment is a switch in the "experiments" compound of level.dat.
type Experiment struct {
	Key         string
	Label       string
	Description string
	Enabled     bool // as saved in level.dat
	Pending     *bool
	Known       bool
	// Old marks game drops of earlier years, which have most likely been released.
	Old bool
	// Missing marks a name that the installed server does not contain.
	Missing bool
}

// On reports the value the world will have after the queued edits are applied.
func (e Experiment) On() bool {
	if e.Pending != nil {
		return *e.Pending
	}
	return e.Enabled
}

type knownExperiment struct {
	Key, Label, Description string
	Old                     bool
}

// stableExperiments have kept their names for years. When the server binary can be scanned, only the ones it
// still contains are shown.
var stableExperiments = []knownExperiment{
	{Key: "gametest", Label: "Beta APIs", Description: "Lets add-ons use the beta versions of the script modules, such as @minecraft/server beta."},
	{Key: "upcoming_creator_features", Label: "Upcoming Creator Features", Description: "Add-on features that are still in development."},
	{Key: "experimental_molang_features", Label: "Experimental Molang Features", Description: "Molang queries and functions that are still in development."},
	{Key: "data_driven_biomes", Label: "Custom Biomes", Description: "Biomes defined by behavior packs."},
	{Key: "experimental_creator_cameras", Label: "Experimental Creator Camera Features", Description: "Camera presets and features for add-ons."},
	{Key: "jigsaw_structures", Label: "Data-Driven Jigsaw Structures", Description: "Jigsaw structures defined by behavior packs."},
	{Key: "villager_trades_rebalance", Label: "Villager Trade Rebalancing", Description: "The rebalanced villager trades."},
}

// experimentFlags are bookkeeping fields in the experiments compound, not experiments.
var experimentFlags = []string{"experiments_ever_used", "saved_with_toggled_experiments"}

var (
	experimentKeyRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	dropKeyRe       = regexp.MustCompile(`^y_(\d{4})_drop_(\d{1,2})$`)
)

func dropExperiment(key string, newestYear int) (knownExperiment, bool) {
	m := dropKeyRe.FindStringSubmatch(key)
	if m == nil {
		return knownExperiment{}, false
	}
	year, _ := strconv.Atoi(m[1])
	return knownExperiment{
		Key:         key,
		Label:       fmt.Sprintf("%s game drop %s", m[1], m[2]),
		Description: "Vanilla features of an upcoming game drop. Once the drop is released, this switch has no effect.",
		Old:         newestYear != 0 && year < newestYear,
	}, true
}

// ExperimentCatalog is the list of experiments to offer, read from the installed server binary.
type ExperimentCatalog struct {
	server *Server
	log    *slog.Logger

	mu       sync.Mutex
	scanning bool
	binary   string
	modTime  time.Time
	found    *BinaryExperiments
}

// BinaryExperiments are the experiment names found in a server binary.
type BinaryExperiments struct {
	Stable []string // keys of stableExperiments that the binary contains
	Drops  []string // y_<year>_drop_<n>, newest first
}

func NewExperimentCatalog(server *Server, log *slog.Logger) *ExperimentCatalog {
	return &ExperimentCatalog{server: server, log: log}
}

// List returns the experiments to show. It starts a scan in the background when the server binary is new or
// changed; until the scan is done it returns the stable experiments without the game drops.
func (c *ExperimentCatalog) List() (list []knownExperiment, scanned bool) {
	c.Refresh()
	c.mu.Lock()
	found := c.found
	c.mu.Unlock()
	return catalogFrom(found), found != nil
}

// Refresh scans the server binary in the background if it changed since the last scan.
func (c *ExperimentCatalog) Refresh() {
	path := c.server.Binary()
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.scanning || (path == c.binary && info.ModTime().Equal(c.modTime)) {
		return
	}
	c.scanning = true
	go func() {
		start := time.Now()
		found, err := ScanBinaryExperiments(path)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.scanning = false
		if err != nil {
			c.log.Warn("could not read the experiment names from the server binary", "binary", path, "err", err)
			return
		}
		c.binary, c.modTime, c.found = path, info.ModTime(), found
		c.log.Info("read the experiment names from the server binary", "binary", path,
			"stable", len(found.Stable), "drops", found.Drops, "took", time.Since(start).Round(time.Millisecond))
	}()
}

func catalogFrom(found *BinaryExperiments) []knownExperiment {
	if found == nil {
		return slices.Clone(stableExperiments)
	}
	var out []knownExperiment
	for _, k := range stableExperiments {
		if slices.Contains(found.Stable, k.Key) {
			out = append(out, k)
		}
	}
	newest := newestDropYear(found.Drops)
	for _, key := range found.Drops {
		if d, ok := dropExperiment(key, newest); ok {
			out = append(out, d)
		}
	}
	return out
}

func newestDropYear(keys []string) int {
	newest := 0
	for _, k := range keys {
		if m := dropKeyRe.FindStringSubmatch(k); m != nil {
			y, _ := strconv.Atoi(m[1])
			newest = max(newest, y)
		}
	}
	return newest
}

// ScanBinaryExperiments reads a server binary and collects the experiment names in it. Names are matched as
// whole words, so "gametest" inside "gametests" does not count.
func ScanBinaryExperiments(path string) (*BinaryExperiments, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return scanExperiments(f)
}

func scanExperiments(r io.Reader) (*BinaryExperiments, error) {
	const chunk = 4 << 20
	const overlap = 64 // longer than any name, so a name across two reads is still found
	stable := map[string]bool{}
	drops := map[string]bool{}
	buf := make([]byte, 0, chunk+overlap)
	tmp := make([]byte, chunk)
	for {
		n, err := io.ReadFull(r, tmp)
		buf = append(buf, tmp[:n]...)
		for _, k := range stableExperiments {
			if !stable[k.Key] && containsWord(buf, []byte(k.Key)) {
				stable[k.Key] = true
			}
		}
		findDrops(buf, drops)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return nil, err
		}
		keep := min(overlap, len(buf))
		buf = append(buf[:0], buf[len(buf)-keep:]...)
	}
	out := &BinaryExperiments{}
	for _, k := range stableExperiments {
		if stable[k.Key] {
			out.Stable = append(out.Stable, k.Key)
		}
	}
	for k := range drops {
		out.Drops = append(out.Drops, k)
	}
	slices.SortFunc(out.Drops, func(a, b string) int { return -cmpDrop(a, b) })
	return out, nil
}

func cmpDrop(a, b string) int {
	ma, mb := dropKeyRe.FindStringSubmatch(a), dropKeyRe.FindStringSubmatch(b)
	ya, _ := strconv.Atoi(ma[1])
	yb, _ := strconv.Atoi(mb[1])
	na, _ := strconv.Atoi(ma[2])
	nb, _ := strconv.Atoi(mb[2])
	return cmp.Or(cmp.Compare(ya, yb), cmp.Compare(na, nb))
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func containsWord(b, word []byte) bool {
	for off := 0; ; {
		i := bytes.Index(b[off:], word)
		if i < 0 {
			return false
		}
		i += off
		end := i + len(word)
		if (i == 0 || !isWordByte(b[i-1])) && (end == len(b) || !isWordByte(b[end])) {
			return true
		}
		off = i + 1
	}
}

// findDrops collects names like y_2026_drop_3.
func findDrops(b []byte, into map[string]bool) {
	marker := []byte("_drop_")
	for off := 0; ; {
		i := bytes.Index(b[off:], marker)
		if i < 0 {
			return
		}
		i += off
		off = i + 1
		start := i - 6 // "y_2026"
		if start < 0 || b[start] != 'y' || b[start+1] != '_' || (start > 0 && isWordByte(b[start-1])) {
			continue
		}
		end := i + len(marker)
		for end < len(b) && end-(i+len(marker)) < 3 && b[end] >= '0' && b[end] <= '9' {
			end++
		}
		if end < len(b) && isWordByte(b[end]) {
			continue
		}
		if name := string(b[start:end]); dropKeyRe.MatchString(name) {
			into[name] = true
		}
	}
}

// Experiments lists the experiments of the catalog followed by any other keys the world has or that are queued.
func Experiments(root *nbt.Compound, pending *PendingEdits, catalog []knownExperiment) []Experiment {
	saved := map[string]bool{}
	var order []string
	if c, ok := root.Compound("experiments"); ok {
		for _, f := range c.Fields {
			if slices.Contains(experimentFlags, f.Name) {
				continue
			}
			if b, ok := f.Value.(int8); ok {
				saved[f.Name] = b != 0
				order = append(order, f.Name)
			}
		}
	}
	queued := map[string]bool{}
	if pending != nil {
		for _, e := range pending.Edits {
			if len(e.Path) == 2 && e.Path[0] == "experiments" && !slices.Contains(experimentFlags, e.Path[1]) {
				queued[e.Path[1]] = e.Value != "0"
				if !slices.Contains(order, e.Path[1]) {
					order = append(order, e.Path[1])
				}
			}
		}
	}
	var out []Experiment
	add := func(k knownExperiment, known bool) {
		x := Experiment{Key: k.Key, Label: k.Label, Description: k.Description, Known: known, Old: k.Old, Enabled: saved[k.Key]}
		if q, ok := queued[k.Key]; ok {
			x.Pending = &q
		}
		out = append(out, x)
	}
	for _, k := range catalog {
		add(k, true)
	}
	for _, key := range order {
		if slices.ContainsFunc(catalog, func(k knownExperiment) bool { return k.Key == key }) {
			continue
		}
		if k, ok := stableExperimentByKey(key); ok {
			add(k, false)
		} else if d, ok := dropExperiment(key, 0); ok {
			add(d, false)
		} else {
			add(knownExperiment{Key: key, Label: key}, false)
		}
	}
	return out
}

func stableExperimentByKey(key string) (knownExperiment, bool) {
	i := slices.IndexFunc(stableExperiments, func(k knownExperiment) bool { return k.Key == key })
	if i < 0 {
		return knownExperiment{}, false
	}
	return stableExperiments[i], true
}

// ExperimentEdits returns the edits that switch an experiment. Switching one on also sets the flags the game
// sets when a world is saved with experiments, which mark the world as experimental.
func ExperimentEdits(key string, on bool) ([]LevelEdit, error) {
	if !experimentKeyRe.MatchString(key) || slices.Contains(experimentFlags, key) {
		return nil, fmt.Errorf("%q is not an experiment name", key)
	}
	v := "0"
	if on {
		v = "1"
	}
	edits := []LevelEdit{{Path: []string{"experiments", key}, Type: "byte", Value: v}}
	if on {
		for _, f := range experimentFlags {
			edits = append(edits, LevelEdit{Path: []string{"experiments", f}, Type: "byte", Value: "1"})
		}
	}
	return edits, nil
}
