package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

func levelDatBytes(t *testing.T, name string) string {
	t.Helper()
	b, err := (&nbt.LevelDat{StorageVersion: 10, Root: &nbt.Compound{Fields: []nbt.Field{{Name: "LevelName", Value: name}}}}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCleanWorldName(t *testing.T) {
	for in, want := range map[string]string{
		"My World":               "My World",
		"  §aFancy§r  ":          "Fancy",
		"../etc":                 "_etc",
		"a/b\\c":                 "a_b_c",
		"..":                     "",
		"...hidden":              "hidden",
		"":                       "",
		strings.Repeat("x", 100): strings.Repeat("x", 64),
	} {
		if got := CleanWorldName(in); got != want {
			t.Errorf("CleanWorldName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnpackWorld(t *testing.T) {
	dir := t.TempDir()
	w := NewWorlds(dir)

	// an .mcworld has the world at its root
	arc := writeArchive(t, dir, "a.mcworld", zipBytes(t, map[string]string{
		"level.dat": levelDatBytes(t, "Castle"), "levelname.txt": "Castle Build\n", "db/CURRENT": "MANIFEST-1",
	}))
	u, err := w.Unpack(arc, "a.mcworld")
	if err != nil {
		t.Fatal(err)
	}
	if u.LevelName != "Castle" || u.SuggestedName("a.mcworld") != "Castle Build" || len(u.Warnings) != 0 {
		t.Errorf("unpacked %+v", u)
	}
	u.Cleanup()

	// a zip of a world folder, made on a Mac, without levelname.txt and db
	arc = writeArchive(t, dir, "b.zip", zipBytes(t, map[string]string{
		"My Server World/level.dat": levelDatBytes(t, "Survival"), "__MACOSX/My Server World/._level.dat": "junk",
	}))
	u, err = w.Unpack(arc, "b.zip")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(u.Dir) != "My Server World" || u.SuggestedName("b.zip") != "Survival" || len(u.Warnings) != 1 {
		t.Errorf("unpacked %+v", u)
	}
	u.Cleanup()

	for name, files := range map[string]map[string]string{
		"no world":       {"readme.txt": "hi"},
		"two worlds":     {"a/level.dat": levelDatBytes(t, "A"), "b/level.dat": levelDatBytes(t, "B")},
		"bad level.dat":  {"level.dat": "not nbt"},
		"path traversal": {"../../evil/level.dat": levelDatBytes(t, "X")},
	} {
		arc := writeArchive(t, dir, "bad.zip", zipBytes(t, files))
		if u, err := w.Unpack(arc, "bad.zip"); err == nil {
			u.Cleanup()
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
		t.Error("an archive wrote outside the data directory")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, ".tmp")); len(entries) != 0 {
		t.Errorf("temporary folders left behind: %v", entries)
	}
}

func TestReplaceAndAddWorld(t *testing.T) {
	dir := t.TempDir()
	w := NewWorlds(dir)
	os.MkdirAll(filepath.Join(dir, "worlds", "Bedrock level", "db"), 0o755)
	os.WriteFile(filepath.Join(dir, "worlds", "Bedrock level", "level.dat"), []byte(levelDatBytes(t, "Old")), 0o644)

	unpack := func(name string) *UnpackedWorld {
		arc := writeArchive(t, dir, "up.mcworld", zipBytes(t, map[string]string{"level.dat": levelDatBytes(t, name), "db/CURRENT": "x"}))
		u, err := w.Unpack(arc, "up.mcworld")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(u.Cleanup)
		return u
	}

	// a second upload replaces the first queued one
	if _, err := w.QueueReplace(unpack("First"), "Bedrock level", "first.mcworld"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.QueueReplace(unpack("New"), "Bedrock level", "new.mcworld"); err != nil {
		t.Fatal(err)
	}
	if staged, _ := os.ReadDir(filepath.Join(dir, worldImportDir)); len(staged) != 1 {
		t.Errorf("%d staged worlds", len(staged))
	}
	// nothing changes until the server starts
	list, _ := w.List("Bedrock level")
	if len(list) != 1 || list[0].LevelName != "Old" || !list[0].Active {
		t.Errorf("before start: %+v", list)
	}

	if code := prepareStart(dir); code != 0 {
		t.Fatalf("prepareStart = %d", code)
	}
	list, _ = w.List("Bedrock level")
	if len(list) != 1 || list[0].LevelName != "New" {
		t.Errorf("after start: %+v", list)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, worldBackupsDir, "Bedrock level-*", "level.dat"))
	if len(backups) != 1 {
		t.Errorf("backups %v", backups)
	}
	if imp, _ := w.Pending(); imp != nil {
		t.Error("the import is still queued")
	}

	// adding a new folder
	folder, err := w.AddNew(unpack("Other"), "Creative")
	if err != nil || folder != "Creative" {
		t.Fatalf("AddNew %q %v", folder, err)
	}
	if _, err := w.AddNew(unpack("Other"), "Creative"); err == nil {
		t.Error("an existing folder was overwritten")
	}
	if err := w.Delete("Bedrock level", "Bedrock level"); err == nil {
		t.Error("the active world was deleted")
	}
	if err := w.Delete("../worlds", "Bedrock level"); err == nil {
		t.Error("a path outside worlds/ was accepted")
	}
	if err := w.Delete("Creative", "Bedrock level"); err != nil {
		t.Error(err)
	}
}

func TestWorldUploadPage(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "server.properties"), []byte("level-name=W\n"), 0o644)
	app := newTestApp(t, dir)
	srv := httptest.NewServer(app.routes())
	defer srv.Close()
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.PostForm(srv.URL+"/login", url.Values{"password": {"secret"}})
	if err != nil {
		t.Fatal(err)
	}
	cookie := resp.Cookies()[0]

	upload := func(mode, name, file string, content []byte) string {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("mode", mode)
		mw.WriteField("name", name)
		fw, _ := mw.CreateFormFile("file", file)
		fw.Write(content)
		mw.Close()
		req, _ := http.NewRequest("POST", srv.URL+"/world/worlds/upload", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.AddCookie(cookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		loc, _ := url.Parse(resp.Header.Get("Location"))
		req, _ = http.NewRequest("GET", srv.URL+loc.String(), nil)
		req.AddCookie(cookie)
		resp, err = client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	world := zipBytes(t, map[string]string{"level.dat": levelDatBytes(t, "Uploaded"), "db/CURRENT": "x"})

	if body := upload("new", "", "Fancy.mcworld", world); !strings.Contains(body, "worlds/Uploaded") || !strings.Contains(body, "LEVEL_NAME") {
		t.Errorf("add new: %s", body)
	}
	if body := upload("replace", "", "Fancy.mcworld", world); !strings.Contains(body, "replaces the world “W” when the server restarts") {
		t.Errorf("replace: %s", body)
	}
	if body := upload("replace", "", "notes.txt", []byte("x")); !strings.Contains(body, "only .mcworld and .zip") {
		t.Errorf("wrong type: %s", body)
	}
	if body := upload("replace", "", "empty.zip", zipBytes(t, map[string]string{"a.txt": "x"})); !strings.Contains(body, "no level.dat found") {
		t.Errorf("no world: %s", body)
	}
}
