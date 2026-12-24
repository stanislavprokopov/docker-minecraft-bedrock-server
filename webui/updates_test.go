package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.26.70.3", "1.26.70.3", 0},
		{"1.26.80.1", "1.26.70.3", 1},
		{"1.26.70.10", "1.26.70.9", 1},
		{"1.27.0.22", "1.26.100.1", 1},
		{"1.26.70", "1.26.70.0", 0},
		{"1.26.69", "1.26.70.3", -1},
	} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%s, %s) = %d", c.a, c.b, got)
		}
	}
}

const linksJSON = `{"result":{"links":[
 {"downloadType":"serverBedrockWindows","downloadUrl":"https://example/bin-win/bedrock-server-1.26.80.1.zip"},
 {"downloadType":"serverBedrockLinux","downloadUrl":"https://example/bin-linux/bedrock-server-1.26.80.1.zip"},
 {"downloadType":"serverBedrockPreviewLinux","downloadUrl":"https://example/bin-linux-preview/bedrock-server-1.27.0.22.zip"}]}}`

const processedJSON = `{"release":{
 "1.26.9":{"linux":{"url":"https://example/bedrock-server-1.26.9.1.zip"}},
 "1.26.70":{"linux":{"url":"https://example/bedrock-server-1.26.70.3.zip"}},
 "1.26.100":{"linux":{"url":"https://example/bedrock-server-1.26.100.2.zip"}}},
 "preview":{"1.27.0":{"linux":{"url":"https://example/bedrock-server-1.27.0.30.zip"}}}}`

func TestUpdateChecker(t *testing.T) {
	var agent string
	mux := http.NewServeMux()
	mux.HandleFunc("/links", func(w http.ResponseWriter, r *http.Request) { agent = r.UserAgent(); io.WriteString(w, linksJSON) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusBadGateway) })
	mux.HandleFunc("/processed", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, processedJSON) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bedrock_server-1.26.70.3"), nil, 0o755)
	newChecker := func(links []string, preview bool, setting string) *UpdateChecker {
		return &UpdateChecker{
			LinksURLs: links, ProcessedURL: srv.URL + "/processed", Setting: setting, Preview: preview, Interval: 1,
			server: NewServer(dir), client: srv.Client(), log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
	}
	ctx := context.Background()

	u := newChecker([]string{srv.URL + "/links"}, false, "LATEST")
	u.Check(ctx)
	st := u.State()
	if st.Latest != "1.26.80.1" || !st.Available() || !st.AutoUpdates() || st.Installed != "1.26.70.3" || agent != "itzg/minecraft-bedrock-server" {
		t.Errorf("release: %+v (agent %q)", st, agent)
	}

	u = newChecker([]string{srv.URL + "/links"}, true, "PREVIEW")
	u.Check(ctx)
	if st := u.State(); st.Latest != "1.27.0.22" || st.Channel != "preview" {
		t.Errorf("preview: %+v", st)
	}

	// the processed index is used when the links fail, and its newest version wins
	u = newChecker([]string{srv.URL + "/broken"}, false, "1.26.70.3")
	u.Check(ctx)
	if st := u.State(); st.Latest != "1.26.100.2" || !st.Available() || st.AutoUpdates() || st.Err != "" {
		t.Errorf("fallback: %+v", st)
	}

	// everything failing keeps the error and no version
	u = newChecker([]string{srv.URL + "/broken"}, false, "LATEST")
	u.ProcessedURL = srv.URL + "/broken"
	u.Check(ctx)
	if st := u.State(); st.Latest != "" || st.Available() || !strings.Contains(st.Err, "502") {
		t.Errorf("failure: %+v", st)
	}

	// the dashboard shows the notice
	app := newTestApp(t, dir)
	app.updates = newChecker([]string{srv.URL + "/links"}, false, "1.26.70.3")
	app.updates.Check(ctx)
	html, err := app.partialString("status", app.status(httptest.NewRequest("GET", "/status", nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Bedrock server 1.26.80.1 is available", "this server runs 1.26.70.3", "does not update by itself"} {
		if !strings.Contains(html, want) {
			t.Errorf("status does not contain %q", want)
		}
	}
}

func TestUpdateButton(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "bedrock_server-1.26.70.3"), nil, 0o755)
	app := newTestApp(t, dir)
	app.updates.state = UpdateState{Latest: "1.26.80.1"}

	render := func(setting string) string {
		app.updates.Setting = setting
		html, err := app.partialString("status", app.status(httptest.NewRequest("GET", "/status", nil)))
		if err != nil {
			t.Fatal(err)
		}
		return html
	}
	if html := render("LATEST"); !strings.Contains(html, `hx-post="/server/update"`) {
		t.Error("no update button with VERSION=LATEST")
	}
	if html := render("1.26.70.3"); strings.Contains(html, `hx-post="/server/update"`) {
		t.Error("update button shown for a fixed VERSION")
	}

	// a fixed VERSION is refused, and without a running server nothing is flagged
	for _, setting := range []string{"1.26.70.3", "LATEST"} {
		app.updates.Setting = setting
		rec := httptest.NewRecorder()
		app.handleUpdate(rec, httptest.NewRequest("POST", "/server/update", nil))
		if !strings.Contains(rec.Body.String(), "error") {
			t.Errorf("%s: %s", setting, rec.Body)
		}
		if _, err := os.Stat(filepath.Join(dir, restartFlagFile)); !os.IsNotExist(err) {
			t.Errorf("%s: restart flag left behind", setting)
		}
	}
}
