package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UpdateChecker looks up the newest server version with the same sources as bedrock-entry.sh.
type UpdateChecker struct {
	// LinksURLs return {"result":{"links":[{"downloadType":"serverBedrockLinux","downloadUrl":"…-1.2.3.4.zip"}]}}
	LinksURLs []string
	// ProcessedURL returns {"release":{"1.2.3":{"linux":{"url":…}}},"preview":{…}}; it is used when the others fail.
	ProcessedURL string
	// Setting is the VERSION the container was started with, such as LATEST, PREVIEW or 1.26.70.3.
	Setting  string
	Preview  bool
	Interval time.Duration

	server *Server
	client *http.Client
	log    *slog.Logger

	checkMu sync.Mutex
	mu      sync.Mutex
	state   UpdateState
}

// UpdateState is the result of the last check.
type UpdateState struct {
	Enabled   bool
	Channel   string // release or preview
	Latest    string
	Installed string
	CheckedAt time.Time
	Err       string
	Setting   string
}

// Available reports whether the newest version is newer than the installed one.
func (s UpdateState) Available() bool {
	return s.Latest != "" && s.Installed != "" && compareVersions(s.Latest, s.Installed) > 0
}

// AutoUpdates reports whether the container downloads the newest version when it starts.
func (s UpdateState) AutoUpdates() bool {
	v := strings.ToUpper(s.Setting)
	return v == "LATEST" || v == "PREVIEW"
}

func NewUpdateChecker(server *Server, log *slog.Logger) *UpdateChecker {
	links := envOr("DOWNLOAD_LINKS_URL", "https://net.web.minecraft-services.net/api/v1.0/download/links")
	secondary := envOr("DOWNLOAD_SECONDARY_LINKS_URL", links)
	urls := []string{links}
	if secondary != links {
		urls = append(urls, secondary)
	}
	if !isTrue(envOr("USE_MINECRAFT_SERVICES", "true")) {
		urls = nil
	}
	setting := envOr("SERVER_VERSION_SETTING", "LATEST")
	return &UpdateChecker{
		LinksURLs:    urls,
		ProcessedURL: envOr("PROCESSED_DOWNLOAD_LINKS_URL", "https://raw.githubusercontent.com/kittizz/bedrock-server-downloads/refs/heads/main/bedrock-server-downloads.json"),
		Setting:      setting,
		Preview:      strings.EqualFold(setting, "PREVIEW") || isTrue(os.Getenv("PREVIEW")),
		Interval:     time.Duration(envInt("WEB_UI_UPDATE_CHECK_HOURS", 6)) * time.Hour,
		server:       server,
		client:       &http.Client{Timeout: 20 * time.Second},
		log:          log,
	}
}

// State returns the result of the last check, with the installed version as it is now.
func (u *UpdateChecker) State() UpdateState {
	u.mu.Lock()
	s := u.state
	u.mu.Unlock()
	s.Enabled = u.Interval > 0
	s.Setting = u.Setting
	s.Channel = u.channel()
	s.Installed = u.server.Version()
	return s
}

func (u *UpdateChecker) channel() string {
	if u.Preview {
		return "preview"
	}
	return "release"
}

// Run checks when the web UI starts and then at every interval, until ctx ends.
func (u *UpdateChecker) Run(ctx context.Context) {
	if u.Interval <= 0 {
		return
	}
	for {
		u.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(u.Interval):
		}
	}
}

// Check looks up the newest version now. Checks do not overlap; a second caller waits for the first.
func (u *UpdateChecker) Check(ctx context.Context) {
	u.checkMu.Lock()
	defer u.checkMu.Unlock()
	latest, err := u.lookup(ctx)
	u.mu.Lock()
	u.state.CheckedAt = time.Now()
	if err != nil {
		u.state.Err = err.Error()
	} else {
		u.state.Latest, u.state.Err = latest, ""
	}
	u.mu.Unlock()
	if err != nil {
		u.log.Warn("could not look up the newest server version", "err", err)
		return
	}
	if installed := u.server.Version(); installed != "" && compareVersions(latest, installed) > 0 {
		u.log.Info("a newer server version is available", "installed", installed, "latest", latest, "channel", u.channel())
	}
}

func (u *UpdateChecker) lookup(ctx context.Context) (string, error) {
	var errs []error
	for _, url := range u.LinksURLs {
		v, err := u.fromLinks(ctx, url)
		if err == nil {
			return v, nil
		}
		errs = append(errs, err)
	}
	if u.ProcessedURL != "" {
		v, err := u.fromProcessed(ctx)
		if err == nil {
			return v, nil
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return "", errors.New("no download index is configured")
	}
	return "", errors.Join(errs...)
}

func (u *UpdateChecker) get(ctx context.Context, url string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "itzg/minecraft-bedrock-server")
	resp, err := u.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(into); err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}

var zipVersionRe = regexp.MustCompile(`bedrock-server-([0-9][0-9.]*[0-9])\.zip`)

func (u *UpdateChecker) fromLinks(ctx context.Context, url string) (string, error) {
	var doc struct {
		Result struct {
			Links []struct {
				DownloadType string `json:"downloadType"`
				DownloadURL  string `json:"downloadUrl"`
			} `json:"links"`
		} `json:"result"`
	}
	if err := u.get(ctx, url, &doc); err != nil {
		return "", err
	}
	want := "serverBedrockLinux"
	if u.Preview {
		want = "serverBedrockPreviewLinux"
	}
	for _, l := range doc.Result.Links {
		if l.DownloadType == want {
			if m := zipVersionRe.FindStringSubmatch(l.DownloadURL); m != nil {
				return m[1], nil
			}
			return "", fmt.Errorf("%s: no version in %s", url, l.DownloadURL)
		}
	}
	return "", fmt.Errorf("%s: no %s download", url, want)
}

func (u *UpdateChecker) fromProcessed(ctx context.Context) (string, error) {
	var doc map[string]map[string]struct {
		Linux struct {
			URL string `json:"url"`
		} `json:"linux"`
	}
	if err := u.get(ctx, u.ProcessedURL, &doc); err != nil {
		return "", err
	}
	best := ""
	for key, entry := range doc[u.channel()] {
		v := key
		if m := zipVersionRe.FindStringSubmatch(entry.Linux.URL); m != nil {
			v = m[1]
		}
		if best == "" || compareVersions(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", fmt.Errorf("%s: no %s versions", u.ProcessedURL, u.channel())
	}
	return best, nil
}

// compareVersions compares dotted version numbers; missing parts count as 0, so 1.26.70 equals 1.26.70.0.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(pa), len(pb)) {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if c := cmp.Compare(x, y); c != 0 {
			return c
		}
	}
	return 0
}
