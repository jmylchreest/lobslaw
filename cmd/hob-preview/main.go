// hob-preview runs the real workspace API with an isolated sample worker.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmylchreest/lobslaw/internal/gateway/ui"
	"github.com/jmylchreest/lobslaw/internal/hearth"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:4185", "preview HTTP address")
	dir := flag.String("data", "", "isolated preview data directory (required)")
	assets := flag.String("assets", "internal/gateway/ui/dist", "built console directory")
	flag.Parse()
	if *dir == "" {
		log.Fatal("provide -data for isolated sample data")
	}
	if _, err := os.Stat(filepath.Join(*assets, "index.html")); err != nil {
		log.Fatal("build web first: ", err)
	}
	s, err := hearth.Open(*dir, hearth.SampleOptions())
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go s.Run(ctx)
	mux := http.NewServeMux()
	account := func(r *http.Request) string {
		if c, e := r.Cookie("hob_sample_account"); e == nil && c.Value == "reviewer" {
			return "reviewer"
		}
		return "james"
	}
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	serve := func(w http.ResponseWriter, r *http.Request) { s.Serve(w, r, "user:"+account(r)) }
	mux.HandleFunc("/v1/hearth", serve)
	mux.HandleFunc("/v1/hearth/", serve)
	mux.HandleFunc("/v1/session", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]string{"user_id": account(r)}) })
	mux.HandleFunc("POST /v1/sample-account", func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query().Get("as")
		if v != "reviewer" {
			v = "james"
		}
		http.SetCookie(w, &http.Cookie{Name: "hob_sample_account", Value: v, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		write(w, map[string]string{"user_id": v})
	})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		f := map[string]bool{"available": true, "supported": true, "enabled": true, "authorised": true, "configured": true}
		write(w, map[string]any{"compute": f, "compute-teams": f, "ui-web": f, "hearth": true})
	})
	mux.HandleFunc("GET /v1/bots", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		for i, id := range []string{"bracken", "hazel", "quill"} {
			items = append(items, map[string]any{"id": id, "display_name": []string{"Bracken", "Hazel", "Quill"}[i], "description": []string{"Plans, hands off and brings answers back", "Finds and checks sources", "Turns notes into reports"}[i], "enabled": true, "is_coordinator": i == 0, "group_id": "hollow", "instructions": "", "tools": []string{}, "may_message": []string{}, "revision": 1})
		}
		write(w, map[string]any{"bots": items})
	})
	chat := func(w http.ResponseWriter, r *http.Request) { s.SampleConversation(w, r, "user:"+account(r)) }
	mux.HandleFunc("/v1/chat-turns", chat)
	mux.HandleFunc("/v1/chat-turns/", chat)
	mux.HandleFunc("/v1/activity", chat)
	mux.HandleFunc("/v1/inbox/", chat)
	mux.HandleFunc("/v1/sessions/", chat)
	mux.HandleFunc("/v1/bots/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/v1/bots/")
		names := map[string]string{"bracken": "Bracken", "hazel": "Hazel", "quill": "Quill"}
		roles := map[string]string{"bracken": "Coordinates the team and brings their findings back to you", "hazel": "Research and sources", "quill": "Writing and reports"}
		if r.Method == "GET" && names[id] != "" {
			write(w, map[string]any{"id": id, "display_name": names[id], "description": roles[id], "enabled": true, "is_coordinator": id == "bracken", "group_id": "hollow", "instructions": "", "tools": []string{}, "may_message": []string{}, "revision": 1})
			return
		}
		chat(w, r)
	})
	mux.HandleFunc("GET /v1/groups", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"groups": []any{map[string]any{"id": "hollow", "name": "Hollow Lane workshop", "is_default": true, "bots": 3, "revision": 1}}})
	})
	mux.HandleFunc("GET /v1/task-approvals", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]any{"records": []any{}}) })
	mux.HandleFunc("GET /v1/bots/{bot}/schedule-receipts", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]any{"receipts": []any{}}) })
	mux.HandleFunc("GET /v1/uploads", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"enabled": false, "media_types": []string{}, "max_bytes": 0, "max_files": 0})
	})
	mux.HandleFunc("GET /v1/hearth/daily-agenda", sampleDailyAgenda)
	mux.HandleFunc("GET /v1/learned-reviews", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]any{"reviews": []any{}}) })
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "This integration is not configured in the sample workspace", http.StatusServiceUnavailable)
	})
	files := http.FileServer(http.Dir(*assets))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || strings.Contains(filepath.Base(r.URL.Path), ".") {
			files.ServeHTTP(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(*assets, "index.html"))
	})
	httpServer := &http.Server{Addr: *addr, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second, Handler: ui.WithSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "same-origin workspace request required", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}))}
	go func() { <-ctx.Done(); _ = httpServer.Close() }()
	log.Printf("Hob sample workspace: http://%s", *addr)
	log.Print(httpServer.ListenAndServe())
}
