// Command bds-web serves a small web dashboard for the Bedrock Dedicated Server that runs in the same container.
//
// It shows the server state, sends console commands, edits game rules, browses and edits the files in the data
// directory, and installs add-ons (.mcaddon, .mcpack) into the development pack directories.
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

type Config struct {
	Addr        string
	DataDir     string
	ConsoleLog  string
	Password    string
	MaxUploadMB int64
}

type App struct {
	cfg       Config
	server    *Server
	console   *Console
	files     *FileStore
	addons    *Addons
	level     *LevelStore
	worlds    *Worlds
	catalog   *ExperimentCatalog
	updates   *UpdateChecker
	sessions  *Sessions
	templates *Templates
	log       *slog.Logger
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "prepare-start" {
		os.Exit(prepareStart(envOr("DATA_DIR", "/data")))
	}
	cfg := Config{
		Addr:        envOr("WEB_UI_ADDRESS", ":"+envOr("WEB_UI_PORT", "8080")),
		DataDir:     envOr("DATA_DIR", "/data"),
		Password:    os.Getenv("WEB_UI_PASSWORD"),
		MaxUploadMB: envInt("WEB_UI_MAX_UPLOAD_MB", 512),
	}
	flag.StringVar(&cfg.Addr, "addr", cfg.Addr, "listen address")
	flag.StringVar(&cfg.DataDir, "data", cfg.DataDir, "server data directory")
	flag.StringVar(&cfg.ConsoleLog, "console-log", os.Getenv("CONSOLE_LOG"), "file that receives the server console output (default <data>/logs/console.log)")
	flag.Parse()
	if cfg.ConsoleLog == "" {
		cfg.ConsoleLog = filepath.Join(cfg.DataDir, "logs", "console.log")
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})).With("component", "web")

	if err := run(cfg, log); err != nil {
		log.Error("web UI failed", "err", err)
		os.Exit(1)
	}
}

func run(cfg Config, log *slog.Logger) error {
	var err error
	if cfg.Password == "" {
		cfg.Password, err = loadOrCreatePassword(filepath.Join(cfg.DataDir, ".web-ui-password"), log)
		if err != nil {
			return err
		}
	}

	files, err := NewFileStore(cfg.DataDir)
	if err != nil {
		return err
	}
	defer files.Close()

	tmpl, err := LoadTemplates()
	if err != nil {
		return err
	}

	server := NewServer(cfg.DataDir)
	console := NewConsole(cfg.ConsoleLog, server)
	app := &App{
		cfg:       cfg,
		server:    server,
		console:   console,
		files:     files,
		addons:    NewAddons(cfg.DataDir, server),
		level:     NewLevelStore(cfg.DataDir),
		worlds:    NewWorlds(cfg.DataDir),
		catalog:   NewExperimentCatalog(server, log),
		updates:   NewUpdateChecker(server, log),
		sessions:  NewSessions(),
		templates: tmpl,
		log:       log,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go console.Run(ctx)
	app.catalog.Refresh()
	go app.updates.Run(ctx)

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Info("web UI listening", "addr", cfg.Addr)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))

	mux.HandleFunc("GET /login", a.handleLoginPage)
	mux.HandleFunc("POST /login", a.handleLogin)

	auth := http.NewServeMux()
	auth.HandleFunc("POST /logout", a.handleLogout)

	auth.HandleFunc("GET /{$}", a.handleDashboard)
	auth.HandleFunc("GET /status", a.handleStatus)

	auth.HandleFunc("GET /console", a.handleConsole)
	auth.HandleFunc("GET /console/stream", a.handleConsoleStream)
	auth.HandleFunc("POST /console/command", a.handleCommand)

	auth.HandleFunc("GET /gamerules", a.handleGameRules)
	auth.HandleFunc("POST /gamerules", a.handleSetGameRule)

	auth.HandleFunc("GET /files", a.handleFiles)
	auth.HandleFunc("GET /files/edit", a.handleEditFile)
	auth.HandleFunc("POST /files/save", a.handleSaveFile)
	auth.HandleFunc("POST /files/upload", a.handleUpload)
	auth.HandleFunc("POST /files/mkdir", a.handleMkdir)
	auth.HandleFunc("POST /files/delete", a.handleDelete)
	auth.HandleFunc("GET /files/download", a.handleDownload)

	auth.HandleFunc("GET /addons", a.handleAddons)
	auth.HandleFunc("POST /addons/upload", a.handleAddonUpload)
	auth.HandleFunc("POST /addons/toggle", a.handleAddonToggle)
	auth.HandleFunc("POST /addons/delete", a.handleAddonDelete)

	auth.HandleFunc("GET /world", a.handleWorld)
	auth.HandleFunc("POST /world/experiments", a.handleSetExperiment)
	auth.HandleFunc("POST /world/discard", a.handleDiscardEdits)
	auth.HandleFunc("GET /world/pending", a.handlePendingEdits)
	auth.HandleFunc("GET /world/leveldat", a.handleLevelDat)
	auth.HandleFunc("GET /world/worlds", a.handleWorlds)
	auth.HandleFunc("POST /world/worlds/upload", a.handleWorldUpload)
	auth.HandleFunc("POST /world/worlds/cancel", a.handleWorldImportCancel)
	auth.HandleFunc("POST /world/worlds/delete", a.handleWorldDelete)
	auth.HandleFunc("GET /world/worlds/download", a.handleWorldDownload)
	auth.HandleFunc("POST /world/leveldat/set", a.handleSetLevelValue)

	auth.HandleFunc("POST /server/restart", a.handleRestart)
	auth.HandleFunc("POST /server/update", a.handleUpdate)
	auth.HandleFunc("POST /updates/check", a.handleCheckUpdates)

	mux.Handle("/", a.requireAuth(auth))
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		next.ServeHTTP(w, r)
	})
}

// prepareStart applies what the web UI queued while the server ran: an uploaded world that replaces a world,
// then level.dat changes. The entry script runs it before each server start. A failure is reported but does
// not stop the server from starting.
func prepareStart(dataDir string) int {
	rc := 0
	imp, backup, err := NewWorlds(dataDir).ApplyPending()
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "Could not replace the world with the one uploaded in the web UI: %v\n", err)
		rc = 1
	case imp != nil && backup != "":
		fmt.Printf("Replaced the world %q with %s from the web UI; the previous world was moved to %s\n", imp.World, imp.Source, backup)
	case imp != nil:
		fmt.Printf("Installed %s from the web UI as the world %q\n", imp.Source, imp.World)
	}
	return max(rc, applyLevelEdits(dataDir))
}

// applyLevelEdits writes the queued level.dat changes.
func applyLevelEdits(dataDir string) int {
	p, path, err := NewLevelStore(dataDir).ApplyPending()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && p != nil {
			fmt.Printf("The level.dat changes for world %q wait until the world exists\n", p.World)
			return 0
		}
		fmt.Fprintf(os.Stderr, "Could not apply the level.dat changes queued in the web UI: %v\n", err)
		return 1
	}
	if path != "" {
		fmt.Printf("Applied %d level.dat change(s) from the web UI to %s; the previous file is kept as level.dat.bak\n", len(p.Edits), path)
	}
	return 0
}

// loadOrCreatePassword keeps a generated password in the data directory so that it survives restarts.
func loadOrCreatePassword(path string, log *slog.Logger) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if p := strings.TrimSpace(string(b)); p != "" {
			log.Info("using the web UI password from " + path + "; set WEB_UI_PASSWORD to choose one")
			return p, nil
		}
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	p := hex.EncodeToString(buf)
	if err := os.WriteFile(path, []byte(p+"\n"), 0o600); err != nil {
		return "", err
	}
	log.Info("generated a web UI password and saved it to "+path+"; set WEB_UI_PASSWORD to choose one", "password", p)
	return p, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int64) int64 {
	var n int64
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
