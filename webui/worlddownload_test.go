package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseSaveQuery(t *testing.T) {
	lines := func(raw ...string) []Line {
		var out []Line
		for _, r := range raw {
			out = append(out, ParseLine(r))
		}
		return out
	}
	if _, ok, err := parseSaveQuery(lines("[2026-12-25 10:00:00:001 INFO] A previous save has not been completed."), "W"); ok || err != nil {
		t.Errorf("not ready: ok %v err %v", ok, err)
	}

	files, ok, err := parseSaveQuery(lines(
		"[2026-12-25 10:00:00:001 INFO] Data saved. Files are now ready to be copied.",
		"My, World/db/000005.ldb:1234, My, World/db/CURRENT:16, My, World/level.dat:2345",
	), "My, World")
	want := []worldFile{{"db/000005.ldb", 1234}, {"db/CURRENT", 16}, {"level.dat", 2345}}
	if err != nil || !ok || !reflect.DeepEqual(files, want) {
		t.Errorf("got %v %v %v", files, ok, err)
	}

	for _, bad := range []string{
		"Other/level.dat:1",
		"W/../escape:1",
		"W/level.dat:-1",
		"W/level.dat",
		"W//etc/passwd:1",
	} {
		if _, _, err := parseSaveQuery(lines("Data saved. Files are now ready to be copied.", bad), "W"); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestSnapshotTruncatesToSavedLength(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(src, "db"), 0o755)
	os.WriteFile(filepath.Join(src, "db", "000003.log"), []byte("saved-part+written-after-hold"), 0o644)
	os.WriteFile(filepath.Join(src, "level.dat"), []byte("ld"), 0o644)
	if err := snapshotWorld(src, dst, []worldFile{{"db/000003.log", 10}, {"level.dat", 2}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "db", "000003.log")); string(b) != "saved-part" {
		t.Errorf("log copied as %q", b)
	}
	// a file that is shorter than listed is an error, not a silently short copy
	if err := snapshotWorld(src, t.TempDir(), []worldFile{{"level.dat", 99}}); err == nil {
		t.Error("short file: no error")
	}
	// links out of the world are not followed
	os.Symlink("/etc/passwd", filepath.Join(src, "link"))
	if err := snapshotWorld(src, t.TempDir(), []worldFile{{"link", 1}}); err == nil {
		t.Error("symlink: no error")
	}
}

func TestWorldDownload(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "server.properties"), []byte("level-name=W\n"), 0o644)
	world := filepath.Join(dir, "worlds", "Castle")
	os.MkdirAll(filepath.Join(world, "db"), 0o755)
	os.WriteFile(filepath.Join(world, "level.dat"), []byte(levelDatBytes(t, "Castle Build")), 0o644)
	os.WriteFile(filepath.Join(world, "db", "CURRENT"), []byte("MANIFEST-1"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(world, "db", "evil"))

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
	get := func(folder string) *http.Response {
		req, _ := http.NewRequest("GET", srv.URL+"/world/worlds/download?folder="+url.QueryEscape(folder), nil)
		req.AddCookie(cookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp = get("Castle")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Disposition") != `attachment; filename=Castle.mcworld` {
		t.Fatalf("status %d, headers %v", resp.StatusCode, resp.Header)
	}
	if bytes.Contains(body, []byte("root:")) {
		t.Error("the download followed a symlink")
	}

	// what is downloaded can be uploaded again
	arc := writeArchive(t, t.TempDir(), "Castle.mcworld", body)
	u, err := app.worlds.Unpack(arc, "Castle.mcworld")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Cleanup()
	if u.LevelName != "Castle Build" || len(u.Warnings) != 0 {
		t.Errorf("unpacked %+v", u)
	}
	if b, _ := os.ReadFile(filepath.Join(u.Dir, "db", "CURRENT")); string(b) != "MANIFEST-1" {
		t.Errorf("db/CURRENT is %q", b)
	}

	for _, bad := range []string{"../worlds", "", "Missing"} {
		resp := get(bad)
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "error=") {
			t.Errorf("%q: status %d, location %q", bad, resp.StatusCode, resp.Header.Get("Location"))
		}
	}

	req, _ := http.NewRequest("GET", srv.URL+"/world/worlds", nil)
	req.AddCookie(cookie)
	resp, _ = client.Do(req)
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(page), `/world/worlds/download?folder=Castle" hx-boost="false" download`) {
		t.Errorf("no download link on the page")
	}
}
