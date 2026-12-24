package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func fakeBinary(chunks ...string) []byte {
	var b bytes.Buffer
	for _, c := range chunks {
		b.WriteString(c)
		b.WriteByte(0)
	}
	return b.Bytes()
}

func TestScanExperiments(t *testing.T) {
	// "gametest" straddles the 4 MiB read boundary
	pad := bytes.Repeat([]byte{0xcc}, 4<<20-4)
	var b bytes.Buffer
	b.Write(pad)
	b.Write(fakeBinary("gametest"))
	b.Write(fakeBinary(
		"behavior_packs/experimental_creator_cameras", // a path still counts
		"data_driven_biomesX",                         // part of a longer word: no
		"y_2025_drop_3", "y_2026_drop_1", "y_2026_drop_12",
		"xy_2026_drop_9",   // not a whole word
		"y_2026_drop_",     // no number
		"y_20a6_drop_2",    // not a year
		"y_2026_drop_4abc", // followed by letters
		"y_2026_drop_1",    // duplicate
	))
	got, err := scanExperiments(&b)
	if err != nil {
		t.Fatal(err)
	}
	want := &BinaryExperiments{
		Stable: []string{"gametest", "experimental_creator_cameras"},
		Drops:  []string{"y_2026_drop_12", "y_2026_drop_1", "y_2025_drop_3"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scan = %+v, want %+v", got, want)
	}

	cat := catalogFrom(got)
	keys := map[string]knownExperiment{}
	for _, k := range cat {
		keys[k.Key] = k
	}
	if _, ok := keys["data_driven_biomes"]; ok {
		t.Error("a stable experiment missing from the binary is listed")
	}
	if !keys["y_2025_drop_3"].Old || keys["y_2026_drop_1"].Old {
		t.Errorf("old drops: %+v", cat)
	}
	if keys["y_2026_drop_12"].Label != "2026 game drop 12" {
		t.Errorf("label %q", keys["y_2026_drop_12"].Label)
	}
}

func TestExperimentCatalogScansInBackground(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bedrock_server-1.26.70.3")
	os.WriteFile(bin, fakeBinary("gametest", "y_2027_drop_1"), 0o755)
	c := NewExperimentCatalog(NewServer(dir), slog.New(slog.NewTextHandler(io.Discard, nil)))

	var list []knownExperiment
	scanned := false
	for deadline := time.Now().Add(5 * time.Second); !scanned && time.Now().Before(deadline); {
		list, scanned = c.List()
		time.Sleep(10 * time.Millisecond)
	}
	if !scanned || len(list) != 2 || list[0].Key != "gametest" || list[1].Key != "y_2027_drop_1" {
		t.Fatalf("catalog %v %+v", scanned, list)
	}

	// a new server version is scanned again
	os.WriteFile(filepath.Join(dir, "bedrock_server-1.26.80.1"), fakeBinary("gametest", "y_2027_drop_2"), 0o755)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if list, _ = c.List(); len(list) == 2 && list[1].Key == "y_2027_drop_2" {
			return
		}
	}
	t.Errorf("not rescanned: %+v", list)
}

func TestCatalogWithoutBinary(t *testing.T) {
	c := NewExperimentCatalog(NewServer(t.TempDir()), slog.New(slog.NewTextHandler(io.Discard, nil)))
	list, scanned := c.List()
	if scanned || len(list) != len(stableExperiments) {
		t.Errorf("without a binary: %v %d", scanned, len(list))
	}
}
