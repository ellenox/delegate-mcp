package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
)

//go:embed dashboard.html
var dashboardHTML []byte

func writeJSON(w http.ResponseWriter, status int, payload any) {
	b, _ := json.Marshal(payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func newDashboardMux(store *LogStore) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found"})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(dashboardHTML)
	})
	mux.HandleFunc("/api/stats", func(w http.ResponseWriter, r *http.Request) {
		stats, err := store.GetStats()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, stats)
	})
	mux.HandleFunc("/api/calls", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit <= 0 {
			limit = 60
		}
		data, err := store.ListCalls(q.Get("status"), q.Get("task"), limit)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, data)
	})
	mux.HandleFunc("/api/calls/", func(w http.ResponseWriter, r *http.Request) {
		callID := strings.TrimPrefix(r.URL.Path, "/api/calls/")
		if !retryOfRe.MatchString(callID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid call_id"})
			return
		}
		row, err := store.GetCall(callID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if row == nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found"})
			return
		}
		writeJSON(w, http.StatusOK, row)
	})
	return mux
}

func runDashboard(args []string) error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("dashboard", flag.ContinueOnError)
	host := fs.String("host", cfg.DashboardHost, "Listen host")
	port := fs.Int("port", cfg.DashboardPort, "Listen port")
	dbFlag := fs.String("db", "", "Path to SQLite log DB")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dbPath := *dbFlag
	if dbPath == "" {
		dbPath = resolveDBPathFromConfig(cfg)
	}
	if dbPath == "" {
		dbPath = defaultDBPath()
	}
	store, err := OpenLogStore(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *host, *port))
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "Delegate MCP Dashboard listening on http://%s (db: %s)\n", ln.Addr().String(), store.Path)
	return http.Serve(ln, newDashboardMux(store))
}
