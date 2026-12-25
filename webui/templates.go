package main

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"
)

var pages = []string{"login", "dashboard", "console", "gamerules", "files", "edit", "addons", "world", "leveldat", "worlds"}

// Templates holds one template set per page; each set contains the layout and the shared partials.
type Templates struct {
	pages    map[string]*template.Template
	partials *template.Template
}

func LoadTemplates() (*Templates, error) {
	base, err := template.New("").Funcs(templateFuncs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html")
	if err != nil {
		return nil, err
	}
	t := &Templates{pages: map[string]*template.Template{}, partials: base}
	for _, p := range pages {
		clone, err := base.Clone()
		if err != nil {
			return nil, err
		}
		if _, err := clone.ParseFS(templateFS, "templates/"+p+".html"); err != nil {
			return nil, fmt.Errorf("template %s: %w", p, err)
		}
		t.pages[p] = clone
	}
	return t, nil
}

// render writes a full page; htmx boosted navigation swaps the body of it.
func (a *App) render(w http.ResponseWriter, r *http.Request, page string, data map[string]any) {
	t, ok := a.templates.pages[page]
	if !ok {
		http.Error(w, "unknown page", http.StatusInternalServerError)
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	data["Page"] = page
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		a.log.Error("rendering page", "page", page, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

// partial writes one named template from partials.html.
func (a *App) partial(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := a.templates.partials.ExecuteTemplate(&buf, name, data); err != nil {
		a.log.Error("rendering partial", "name", name, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (a *App) partialString(name string, data any) (string, error) {
	var buf bytes.Buffer
	err := a.templates.partials.ExecuteTemplate(&buf, name, data)
	return buf.String(), err
}

var templateFuncs = template.FuncMap{
	"bytes": humanBytes,
	"duration": func(d time.Duration) string {
		d = d.Truncate(time.Second)
		days := d / (24 * time.Hour)
		d -= days * 24 * time.Hour
		if days > 0 {
			return fmt.Sprintf("%dd %s", days, d)
		}
		return d.String()
	},
	"pct": func(f float64) string { return fmt.Sprintf("%.1f%%", f) },
	"ago": func(t time.Time) string {
		return time.Since(t).Truncate(time.Second).String()
	},
	"time":  func(t time.Time) string { return t.Format("2006-01-02 15:04") },
	"lower": strings.ToLower,
	"join":  strings.Join,
	"memPct": func(used, total uint64) float64 {
		if total == 0 {
			return 0
		}
		return float64(used) / float64(total) * 100
	},
	"levelClass": func(level string) string {
		switch level {
		case "ERROR", "FATAL":
			return "lvl-error"
		case "WARN":
			return "lvl-warn"
		case "INFO":
			return "lvl-info"
		}
		return "lvl-other"
	},
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[fmt.Sprint(kv[i])] = kv[i+1]
		}
		return m
	},
}

func humanBytes(n any) string {
	var v float64
	switch x := n.(type) {
	case int64:
		v = float64(x)
	case uint64:
		v = float64(x)
	case int:
		v = float64(x)
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
