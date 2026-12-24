package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hizkyas/orchestrator/internal/fsm"
	"github.com/hizkyas/orchestrator/internal/store"
)

// Server exposes a read/approval HTTP API for the React inspection UI.
type Server struct {
	Store store.Store
	Orch  *fsm.Orchestrator
}

// NewHandler returns an http.Handler with CORS enabled for local UI development.
func NewHandler(st store.Store, orch *fsm.Orchestrator) http.Handler {
	s := &Server{Store: st, Orch: orch}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/runs", s.handleRuns)
	mux.HandleFunc("/api/runs/", s.handleRunDetail)
	return withCORS(mux)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	runs, err := s.Store.ListRuns()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

type approvalReq struct {
	Reviewer string `json:"reviewer"`
	Note     string `json:"note"`
}

func (s *Server) handleRunDetail(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/runs/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	runID := parts[0]

	if len(parts) == 2 && parts[1] == "stream" {
		s.handleRunStream(w, r, runID)
		return
	}

	if len(parts) == 2 && (parts[1] == "approve" || parts[1] == "reject") {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body approvalReq
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Reviewer == "" {
			body.Reviewer = "ui-reviewer"
		}
		var err error
		if parts[1] == "approve" {
			err = s.Orch.Approve(runID, body.Reviewer, body.Note)
		} else {
			err = s.Orch.Reject(runID, body.Reviewer, body.Note)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rec, _ := s.Store.GetRun(runID)
		writeJSON(w, http.StatusOK, map[string]any{"run": rec})
		return
	}

	if r.Method != http.MethodGet || len(parts) != 1 {
		http.NotFound(w, r)
		return
	}

	rec, err := s.Store.GetRun(runID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	transitions, _ := s.Store.ListTransitions(runID)
	events, _ := s.Store.ListEvents(runID)

	artifacts := map[string]any{}
	for _, kind := range []string{"SpecTicket", "DesignDoc", "BackendPatch", "FrontendPatch", "TestReport", "ReviewVerdict"} {
		if raw, err := s.Store.GetArtifact(runID, kind); err == nil {
			var parsed any
			if json.Unmarshal([]byte(raw), &parsed) == nil {
				artifacts[kind] = parsed
			} else {
				artifacts[kind] = raw
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"run":         rec,
		"transitions": transitions,
		"events":      events,
		"artifacts":   artifacts,
	})
}

func (s *Server) handleRunStream(w http.ResponseWriter, r *http.Request, runID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sendSnapshot := func() bool {
		rec, err := s.Store.GetRun(runID)
		if err != nil {
			return false
		}
		transitions, _ := s.Store.ListTransitions(runID)
		events, _ := s.Store.ListEvents(runID)
		payload, _ := json.Marshal(map[string]any{
			"run":         rec,
			"transitions": transitions,
			"events":      events,
		})
		fmt.Fprintf(w, "data: %s\n\n", payload)
		flusher.Flush()
		return rec.CurrentState == string(fsm.StateApproved) ||
			rec.CurrentState == string(fsm.StateRejected) ||
			rec.CurrentState == string(fsm.StateFailed)
	}

	if sendSnapshot() {
		return
	}
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if sendSnapshot() {
				return
			}
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
