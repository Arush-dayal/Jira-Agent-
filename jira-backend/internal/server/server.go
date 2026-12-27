// Package server exposes the orchestrator over HTTP on a Unix socket.
// It only answers requests; it never pushes updates to the TUI.
package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"agentd/internal/api"
	"agentd/internal/orchestrator"
)

func Handler(o *orchestrator.Orchestrator) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agents", func(w http.ResponseWriter, r *http.Request) {
		reply(w, o.List(), nil)
	})
	mux.HandleFunc("POST /agents", func(w http.ResponseWriter, r *http.Request) {
		var b api.Bundle
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			fail(w, http.StatusBadRequest, "invalid bundle: "+err.Error())
			return
		}
		st, err := o.Start(b)
		if err == nil {
			w.WriteHeader(http.StatusCreated)
		}
		reply(w, st, err)
	})
	mux.HandleFunc("GET /agents/{ticket}", func(w http.ResponseWriter, r *http.Request) {
		st, err := o.Status(r.PathValue("ticket"))
		reply(w, st, err)
	})
	mux.HandleFunc("GET /agents/{ticket}/logs", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("tail"))
		if n <= 0 || n > 2000 {
			n = 100
		}
		lines, err := o.Logs(r.PathValue("ticket"), n)
		reply(w, map[string]any{"ticket": r.PathValue("ticket"), "lines": lines}, err)
	})
	mux.HandleFunc("POST /agents/{ticket}/{action}", func(w http.ResponseWriter, r *http.Request) {
		t := r.PathValue("ticket")
		var st api.Status
		var err error
		switch r.PathValue("action") {
		case "pause":
			st, err = o.Pause(t)
		case "resume":
			st, err = o.Resume(t)
		case "stop":
			st, err = o.Stop(t)
		case "publish":
			st, err = o.Publish(t)
		default:
			fail(w, http.StatusNotFound, "unknown action")
			return
		}
		reply(w, st, err)
	})
	return mux
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, orchestrator.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, orchestrator.ErrBusy), errors.Is(err, orchestrator.ErrRepoBusy):
			code = http.StatusConflict
		case errors.Is(err, orchestrator.ErrFull):
			code = http.StatusTooManyRequests
		}
		fail(w, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(api.Error{Error: msg})
}
