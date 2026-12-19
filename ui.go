package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed ui.html
var uiHTML []byte

// uiOptions are the validated flags for `mcp-lint ui`.
type uiOptions struct {
	Host  string
	Port  int
	Root  string
	Rules string
	Demo  bool
}

func parseUIOptions(args []string, stderr io.Writer) (uiOptions, bool) {
	opts := uiOptions{Host: "127.0.0.1", Port: 8790}
	_, ok := parseFlags("ui", args, stderr, func(fs *flag.FlagSet) {
		fs.StringVar(&opts.Host, "host", opts.Host, "listen host (loopback only)")
		fs.IntVar(&opts.Port, "port", opts.Port, "listen port")
		fs.StringVar(&opts.Root, "root", "", "scan a fake home tree instead of the real machine")
		fs.StringVar(&opts.Rules, "rules", "", "rules file (default: embedded rules.json)")
		fs.BoolVar(&opts.Demo, "demo", false, "use embedded demo fixtures instead of real configs")
	})
	if !ok {
		return uiOptions{}, false
	}
	return opts, true
}

// validateUIOptions keeps the panel loopback-only and the address sane.
func validateUIOptions(o uiOptions) error {
	if o.Port < 1 || o.Port > 65535 {
		return fmt.Errorf("port %d out of range 1-65535", o.Port)
	}
	switch strings.ToLower(strings.TrimSpace(o.Host)) {
	case "", "127.0.0.1", "localhost", "::1":
		return nil
	}
	return fmt.Errorf("host %q rejected: ui only binds loopback (127.0.0.1, localhost, ::1)", o.Host)
}

func cmdUI(args []string, stdout, stderr io.Writer) int {
	opts, ok := parseUIOptions(args, stderr)
	if !ok {
		return 2
	}
	if err := validateUIOptions(opts); err != nil {
		fmt.Fprintf(stderr, "mcp-lint ui: %v\n", err)
		return 2
	}
	rules, err := LoadRules(opts.Rules)
	if err != nil {
		fmt.Fprintf(stderr, "mcp-lint ui: %v\n", err)
		return 2
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	env := selectEnv(opts.Root, opts.Demo)
	addr := net.JoinHostPort(host, strconv.Itoa(opts.Port))
	srv := &http.Server{
		Addr:              addr,
		Handler:           newUIHandler(env, rules),
		ReadHeaderTimeout: 5 * time.Second,
	}
	fmt.Fprintf(stdout, "mcp-lint ui on http://%s  home=%s  rules=%s\n", addr, env.Home, rules.Source)
	if opts.Demo {
		fmt.Fprintln(stdout, "demo mode: bundled testdata/demo fixtures, real configs untouched")
	}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "mcp-lint ui: %v\n", err)
		return 2
	}
	return 0
}

// newUIHandler serves the read-only panel and its API. Scan/audit/report are the
// exact same functions the CLI uses; nothing is cached, so /api/refresh is just
// a fresh scan.
func newUIHandler(env Env, rules Rules) http.Handler {
	mux := http.NewServeMux()

	writeJSON := func(w http.ResponseWriter, v any) {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			http.Error(w, "marshal: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}

	mux.HandleFunc("/api/scan", func(w http.ResponseWriter, r *http.Request) {
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, Scan(env))
	})
	mux.HandleFunc("/api/audit", func(w http.ResponseWriter, r *http.Request) {
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, Audit(Scan(env), rules))
	})
	mux.HandleFunc("/api/report", func(w http.ResponseWriter, r *http.Request) {
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		res := Scan(env)
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, RenderMarkdown(res, Audit(res, rules)))
	})
	mux.HandleFunc("/api/refresh", func(w http.ResponseWriter, r *http.Request) {
		if !allowMethod(w, r, http.MethodGet, http.MethodPost) {
			return
		}
		writeJSON(w, Scan(env))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if !allowMethod(w, r, http.MethodGet) {
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(uiHTML)
	})
	return mux
}

func allowMethod(w http.ResponseWriter, r *http.Request, allowed ...string) bool {
	for _, m := range allowed {
		if r.Method == m {
			return true
		}
	}
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	return false
}
