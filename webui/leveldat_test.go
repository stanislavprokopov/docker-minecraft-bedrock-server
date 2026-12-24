package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itzg/docker-minecraft-bedrock-server/webui/nbt"
)

// writeWorld creates worlds/<name>/level.dat with a few values like the ones the server writes.
func writeWorld(t *testing.T, dir, name string) string {
	t.Helper()
	ld := &nbt.LevelDat{StorageVersion: 10, Root: &nbt.Compound{Fields: []nbt.Field{
		{Name: "LevelName", Value: name},
		{Name: "GameType", Value: int32(0)},
		{Name: "lastOpenedWithVersion", Value: &nbt.List{Elem: nbt.TagInt, Items: []any{int32(1), int32(26), int32(70)}}},
		{Name: "abilities", Value: &nbt.Compound{Fields: []nbt.Field{{Name: "flySpeed", Value: float32(0.05)}}}},
		{Name: "experiments", Value: &nbt.Compound{Fields: []nbt.Field{
			{Name: "experiments_ever_used", Value: int8(0)},
			{Name: "saved_with_toggled_experiments", Value: int8(0)},
		}}},
	}}}
	b, err := ld.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "worlds", name, "level.dat")
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func readLevelDat(t *testing.T, p string) *nbt.LevelDat {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	ld, err := nbt.ParseLevelDat(b)
	if err != nil {
		t.Fatal(err)
	}
	return ld
}

func TestQueueAndApply(t *testing.T) {
	dir := t.TempDir()
	p := writeWorld(t, dir, "W")
	orig, _ := os.ReadFile(p)
	s := NewLevelStore(dir)

	edits, err := ExperimentEdits("gametest", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Queue("W", edits...); err != nil {
		t.Fatal(err)
	}
	if err := s.Queue("W", LevelEdit{Path: []string{"lastOpenedWithVersion", "2"}, Type: "int", Value: "80"}); err != nil {
		t.Fatal(err)
	}
	// setting a value back to what level.dat has drops the edit
	s.Queue("W", LevelEdit{Path: []string{"GameType"}, Type: "int", Value: "1"})
	s.Queue("W", LevelEdit{Path: []string{"GameType"}, Type: "int", Value: "0"})

	pending, _ := s.Pending()
	if len(pending.Edits) != 4 {
		t.Fatalf("queued %d edits: %+v", len(pending.Edits), pending.Edits)
	}
	// level.dat is untouched until the edits are applied
	if now, _ := os.ReadFile(p); string(now) != string(orig) {
		t.Fatal("Queue changed level.dat")
	}

	for _, bad := range []LevelEdit{
		{Path: []string{"GameType"}, Type: "byte", Value: "1"},             // wrong type
		{Path: []string{"GameType"}, Type: "int", Value: "x"},              // not a number
		{Path: []string{"abilities"}, Type: "compound", Value: ""},         // not a scalar
		{Path: []string{"lastOpenedWithVersion"}, Type: "int", Value: "1"}, // a list
	} {
		if err := s.Queue("W", bad); err == nil {
			t.Errorf("Queue accepted %+v", bad)
		}
	}
	if _, err := ExperimentEdits("experiments_ever_used", true); err == nil {
		t.Error("a bookkeeping flag was accepted as an experiment")
	}
	if _, err := ExperimentEdits("../x", true); err == nil {
		t.Error("a bad experiment name was accepted")
	}
	if err := s.Queue("../W", edits...); err == nil {
		t.Error("a world outside worlds/ was accepted")
	}

	applied, path, err := s.ApplyPending()
	if err != nil || path != p || len(applied.Edits) != 4 {
		t.Fatalf("ApplyPending: %v %q %v", applied, path, err)
	}
	ld := readLevelDat(t, p)
	exp, _ := ld.Root.Compound("experiments")
	for _, k := range []string{"gametest", "experiments_ever_used", "saved_with_toggled_experiments"} {
		if v, _ := exp.Get(k); v != int8(1) {
			t.Errorf("experiments.%s = %v", k, v)
		}
	}
	if v, _ := lookup(ld.Root, []string{"lastOpenedWithVersion", "2"}); v != int32(80) {
		t.Errorf("list item = %v", v)
	}
	if bak, _ := os.ReadFile(p + ".bak"); string(bak) != string(orig) {
		t.Error("level.dat.bak is not the previous file")
	}
	if _, err := os.Stat(filepath.Join(dir, pendingEditsFile)); !os.IsNotExist(err) {
		t.Error("the queue was not cleared")
	}

	list := Experiments(ld.Root, nil, stableExperiments)
	if list[0].Key != "gametest" || !list[0].On() {
		t.Errorf("Experiments: %+v", list[0])
	}
}

func TestApplyWaitsForWorld(t *testing.T) {
	dir := t.TempDir()
	s := NewLevelStore(dir)
	os.WriteFile(filepath.Join(dir, pendingEditsFile), []byte(`{"world":"New","edits":[{"path":["experiments","gametest"],"type":"byte","value":"1"}]}`), 0o644)
	if code := applyLevelEdits(dir); code != 0 {
		t.Errorf("exit code %d for a world that does not exist yet", code)
	}
	if p, _ := s.Pending(); len(p.Edits) != 1 {
		t.Error("the edits were dropped")
	}
	// a damaged level.dat fails without losing the edits or the file
	p := filepath.Join(dir, "worlds", "New", "level.dat")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte("garbage!!"), 0o644)
	if code := applyLevelEdits(dir); code != 1 {
		t.Errorf("exit code %d for a damaged level.dat", code)
	}
	if pe, _ := s.Pending(); len(pe.Edits) != 1 || pe.Error == "" {
		t.Errorf("after a failure: %+v", pe)
	}
	if b, _ := os.ReadFile(p); string(b) != "garbage!!" {
		t.Error("the damaged file was changed")
	}
}

func TestExperimentsListsUnknownAndQueued(t *testing.T) {
	root := &nbt.Compound{Fields: []nbt.Field{{Name: "experiments", Value: &nbt.Compound{Fields: []nbt.Field{
		{Name: "experiments_ever_used", Value: int8(1)},
		{Name: "some_old_one", Value: int8(1)},
		{Name: "gametest", Value: int8(1)},
	}}}}}
	pending := &PendingEdits{World: "W", Edits: []LevelEdit{
		{Path: []string{"experiments", "gametest"}, Type: "byte", Value: "0"},
		{Path: []string{"experiments", "brand_new"}, Type: "byte", Value: "1"},
		{Path: []string{"experiments", "experiments_ever_used"}, Type: "byte", Value: "1"},
	}}
	got := map[string]Experiment{}
	for _, e := range Experiments(root, pending, stableExperiments) {
		got[e.Key] = e
	}
	if e := got["gametest"]; !e.Enabled || e.On() || e.Pending == nil {
		t.Errorf("gametest: %+v", e)
	}
	if e := got["some_old_one"]; !e.On() || e.Known {
		t.Errorf("some_old_one: %+v", e)
	}
	if e := got["brand_new"]; !e.On() {
		t.Errorf("brand_new: %+v", e)
	}
	if _, ok := got["experiments_ever_used"]; ok {
		t.Error("a bookkeeping flag is listed as an experiment")
	}
}

func TestWorldPages(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "server.properties"), []byte("level-name=W\n"), 0o644)
	p := writeWorld(t, dir, "W")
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
	do := func(method, path string, form url.Values) (*http.Response, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(form.Encode()))
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		req.AddCookie(cookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}

	_, body := do("GET", "/world", nil)
	for _, want := range []string{"Beta APIs", `name="key" value="gametest"`, "World"} {
		if !strings.Contains(body, want) {
			t.Errorf("/world does not contain %q", want)
		}
	}
	_, body = do("GET", "/world/leveldat", nil)
	for _, want := range []string{"LevelName", "flySpeed", `[&#34;abilities&#34;,&#34;flySpeed&#34;]`, "storage version 10"} {
		if !strings.Contains(body, want) {
			t.Errorf("/world/leveldat does not contain %q", want)
		}
	}

	_, body = do("POST", "/world/experiments", url.Values{"key": {"gametest"}, "enable": {"true", "false"}})
	if !strings.Contains(body, "change(s) wait for a restart") || !strings.Contains(body, "queued") {
		t.Errorf("switching an experiment on did not queue it: %s", body)
	}

	resp, body = do("POST", "/world/leveldat/set", url.Values{"path": {`["abilities","flySpeed"]`}, "value": {"0.1"}})
	if resp.Header.Get("HX-Trigger") != "levelEditsChanged" || !strings.Contains(body, `value="0.1"`) || !strings.Contains(body, "queued") {
		t.Errorf("set value: %v %s", resp.Header, body)
	}
	_, body = do("POST", "/world/leveldat/set", url.Values{"path": {`["GameType"]`}, "value": {"lots"}})
	if !strings.Contains(body, "not a whole number") {
		t.Errorf("an invalid value was not refused: %s", body)
	}
	_, body = do("GET", "/world/pending", nil)
	if !strings.Contains(body, "4 change(s)") {
		t.Errorf("pending box: %s", body)
	}

	// the server is not running here, so a restart is refused and nothing is flagged
	_, body = do("POST", "/server/restart", url.Values{})
	if !strings.Contains(body, "not running") {
		t.Errorf("restart without a server: %s", body)
	}
	if _, err := os.Stat(filepath.Join(dir, restartFlagFile)); !os.IsNotExist(err) {
		t.Error("restart flag written without a running server")
	}

	resp, _ = do("POST", "/world/discard", url.Values{"back": {"/world/leveldat"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/world/leveldat" {
		t.Errorf("discard: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if pe, _ := app.level.Pending(); len(pe.Edits) != 0 {
		t.Error("discard kept the edits")
	}
	if v, _ := lookup(readLevelDat(t, p).Root, []string{"abilities", "flySpeed"}); v != float32(0.05) {
		t.Error("level.dat was changed by the web UI while queuing")
	}
}
