package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func manifestJSON(name, uuid, version, moduleType string) string {
	return `{
  // hand-written manifests often have comments
  "format_version": 2,
  "header": {"name": "` + name + `", "description": "test pack", "uuid": "` + uuid + `", "version": ` + version + `, "min_engine_version": [1, 21, 0]},
  "modules": [{"type": "` + moduleType + `", "uuid": "00000000-0000-0000-0000-00000000000f", "version": [1, 0, 0]},],
  /* and trailing commas */
}`
}

func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func setup(t *testing.T) (*Addons, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.properties"), []byte("level-name=My World\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return NewAddons(dir, NewServer(dir)), dir
}

func writeArchive(t *testing.T, dir, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func readWorld(t *testing.T, dir, file string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "worlds", "My World", file))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	bpUUID = "11111111-1111-1111-1111-111111111111"
	rpUUID = "22222222-2222-2222-2222-222222222222"
)

// An .mcaddon usually holds one .mcpack per pack.
func TestInstallMcaddonWithNestedPacks(t *testing.T) {
	a, dir := setup(t)
	bp := zipBytes(t, map[string]string{
		"manifest.json":    manifestJSON("§aCool Mobs BP", bpUUID, "[1, 2, 3]", "data"),
		"entities/x.json":  "{}",
		"scripts/main.js":  "// script",
		"texts/en_US.lang": "pack.name=ignored",
	})
	rp := zipBytes(t, map[string]string{
		"Cool Mobs RP/manifest.json":       manifestJSON("pack.name", rpUUID, `"2.0.0"`, "resources"),
		"Cool Mobs RP/texts/en_US.lang":    "pack.name=Cool Mobs Resources\t#comment\n",
		"Cool Mobs RP/textures/a.png":      "png",
		"__MACOSX/Cool Mobs RP/._manifest": "junk",
	})
	addon := zipBytes(t, map[string]string{
		"Cool Mobs BP.mcpack": string(bp),
		"Cool Mobs RP.mcpack": string(rp),
		"demo.mcworld":        "ignored",
	})

	res, err := a.Install(writeArchive(t, t.TempDir(), "cool.mcaddon", addon), "cool.mcaddon")
	if err != nil {
		t.Fatalf("install: %v (warnings %v)", err, res)
	}
	if len(res.Packs) != 2 {
		t.Fatalf("installed %d packs, want 2", len(res.Packs))
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "demo.mcworld") {
		t.Errorf("warnings = %v, want one about the world", res.Warnings)
	}

	if _, err := os.Stat(filepath.Join(dir, "development_behavior_packs", "Cool_Mobs_BP", "scripts", "main.js")); err != nil {
		t.Errorf("behavior pack not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "development_resource_packs", "Cool_Mobs_Resources", "textures", "a.png")); err != nil {
		t.Errorf("resource pack not installed under its localized name: %v", err)
	}

	bpw := readWorld(t, dir, "world_behavior_packs.json")
	if len(bpw) != 1 || bpw[0]["pack_id"] != bpUUID || !reflect.DeepEqual(bpw[0]["version"], []any{1.0, 2.0, 3.0}) {
		t.Errorf("world_behavior_packs.json = %v", bpw)
	}
	rpw := readWorld(t, dir, "world_resource_packs.json")
	if len(rpw) != 1 || rpw[0]["pack_id"] != rpUUID || !reflect.DeepEqual(rpw[0]["version"], []any{2.0, 0.0, 0.0}) {
		t.Errorf("world_resource_packs.json = %v", rpw)
	}
}

// Installing a newer version replaces the folder and the version in the world, and keeps other entries and keys.
func TestReinstallReplacesPack(t *testing.T) {
	a, dir := setup(t)
	world := filepath.Join(dir, "worlds", "My World")
	os.MkdirAll(world, 0o755)
	os.WriteFile(filepath.Join(world, "world_behavior_packs.json"), []byte(`[
	  {"pack_id": "`+strings.ToUpper(bpUUID)+`", "version": [1, 0, 0], "subpack": "high"},
	  {"pack_id": "33333333-3333-3333-3333-333333333333", "version": [9, 9, 9]},
	]`), 0o644)

	v1 := zipBytes(t, map[string]string{"manifest.json": manifestJSON("Pack", bpUUID, "[1, 0, 0]", "script"), "old.txt": "old"})
	v2 := zipBytes(t, map[string]string{"manifest.json": manifestJSON("Pack", bpUUID, "[1, 1, 0]", "script"), "new.txt": "new"})
	tmp := t.TempDir()
	if _, err := a.Install(writeArchive(t, tmp, "v1.mcpack", v1), "v1.mcpack"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Install(writeArchive(t, tmp, "v2.mcpack", v2), "v2.mcpack"); err != nil {
		t.Fatal(err)
	}

	entries, _ := os.ReadDir(filepath.Join(dir, "development_behavior_packs"))
	if len(entries) != 1 || entries[0].Name() != "Pack" {
		t.Fatalf("development_behavior_packs = %v, want only Pack", entries)
	}
	if _, err := os.Stat(filepath.Join(dir, "development_behavior_packs", "Pack", "old.txt")); err == nil {
		t.Error("old version still present")
	}
	w := readWorld(t, dir, "world_behavior_packs.json")
	if len(w) != 2 {
		t.Fatalf("world entries = %v", w)
	}
	if !reflect.DeepEqual(w[0]["version"], []any{1.0, 1.0, 0.0}) || w[0]["subpack"] != "high" {
		t.Errorf("updated entry = %v", w[0])
	}

	// disable and enable again, then delete
	if err := a.Toggle(KindBehavior, bpUUID, false); err != nil {
		t.Fatal(err)
	}
	if w := readWorld(t, dir, "world_behavior_packs.json"); len(w) != 1 {
		t.Errorf("after disable: %v", w)
	}
	if err := a.Toggle(KindBehavior, bpUUID, true); err != nil {
		t.Fatal(err)
	}
	packs, err := a.List()
	if err != nil {
		t.Fatal(err)
	}
	var found, unknown bool
	for _, p := range packs {
		if p.UUID == bpUUID && p.Enabled && p.Dev {
			found = true
		}
		if p.Name == "Unknown pack" && p.Enabled {
			unknown = true
		}
	}
	if !found || !unknown {
		t.Errorf("List() = %+v", packs)
	}
	if err := a.Delete(KindBehavior, bpUUID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "development_behavior_packs", "Pack")); err == nil {
		t.Error("pack folder not deleted")
	}
}

func TestInstallRejectsUnsafeArchives(t *testing.T) {
	a, dir := setup(t)
	tmp := t.TempDir()
	cases := map[string]map[string]string{
		"traversal": {"../../evil/manifest.json": "{}"},
		"absolute":  {"/etc/evil": "x"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := a.Install(writeArchive(t, tmp, name+".zip", zipBytes(t, files)), name+".zip")
			if err == nil || !strings.Contains(err.Error(), "unsafe path") {
				t.Errorf("err = %v, want unsafe path", err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
		t.Error("file written outside the data directory")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, ".tmp")); len(entries) != 0 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestInstallSkipsUnsupportedPacks(t *testing.T) {
	a, _ := setup(t)
	skin := zipBytes(t, map[string]string{"manifest.json": manifestJSON("Skins", bpUUID, "[1,0,0]", "skin_pack")})
	_, err := a.Install(writeArchive(t, t.TempDir(), "skins.mcpack", skin), "skins.mcpack")
	if err == nil || !strings.Contains(err.Error(), "no behavior or resource packs") {
		t.Errorf("err = %v", err)
	}
}

func TestExtractBudget(t *testing.T) {
	big := zipBytes(t, map[string]string{"manifest.json": manifestJSON("Big", bpUUID, "[1,0,0]", "data"), "big.bin": strings.Repeat("a", 4096)})
	dir := t.TempDir()
	p := writeArchive(t, dir, "big.zip", big)
	err := extractZipFile(p, filepath.Join(dir, "out"), &extractBudget{bytes: 1000, files: 100}, &InstallResult{})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("err = %v, want too large", err)
	}
}

func TestStripJSONC(t *testing.T) {
	in := `{
  "a": "keep // this and /* this */", // comment
  "b": [1, 2, 3,], /* block
  comment */
  "c": "quote \" and , ]",
}`
	var out map[string]any
	if err := json.Unmarshal(StripJSONC([]byte("\xef\xbb\xbf"+in)), &out); err != nil {
		t.Fatalf("%v: %s", err, StripJSONC([]byte(in)))
	}
	if out["a"] != "keep // this and /* this */" || out["c"] != `quote " and , ]` {
		t.Errorf("strings changed: %v", out)
	}
	if len(out["b"].([]any)) != 3 {
		t.Errorf("b = %v", out["b"])
	}
}

func TestParseVersion(t *testing.T) {
	tests := map[string]any{
		`[1, 2, 3]`:      []int{1, 2, 3},
		`"1.21.0"`:       []int{1, 21, 0},
		`"1.0.0-beta.1"`: "1.0.0-beta.1",
		``:               []int{1, 0, 0},
	}
	for in, want := range tests {
		if got := parseVersion(json.RawMessage(in)); !reflect.DeepEqual(got, want) {
			t.Errorf("parseVersion(%s) = %#v, want %#v", in, got, want)
		}
	}
}

func TestFolderName(t *testing.T) {
	tests := map[string]string{
		"§aCool Mobs BP":    "Cool_Mobs_BP",
		"../../etc":         "etc",
		"Ünïcode pack!":     "n_code_pack",
		"":                  "",
		"a/b\\c:d*e?f\"g<h": "a_b_c_d_e_f_g_h",
	}
	for in, want := range tests {
		if got := folderName(in); got != want {
			t.Errorf("folderName(%q) = %q, want %q", in, got, want)
		}
	}
}
