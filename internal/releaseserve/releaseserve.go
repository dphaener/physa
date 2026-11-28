// Package releaseserve is physa release serve: one HTTP server next to
// production, on one SQLite file. Apps evaluate flags through OpenFeature's
// OFREP, so any OpenFeature SDK with an OFREP provider works, and report
// errors and completed work to /v1/events with the value the flag gave them
// and the same context they evaluated with. Each evaluation counts as an
// exposure. After every exposure and event the server judges the flag: a
// tripped guardrail turns it dark at once, and a flag set to widen by itself
// climbs a rung when it has earned it, up to 50%; reaching everyone takes a
// person. People manage flags through the
// admin API under /v1/flags, which needs the server's token.
package releaseserve

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dphaener/physa/internal/release"
)

// Server serves one store.
type Server struct {
	store *release.Store
	token string
	mu    sync.Mutex // one judgement at a time, so a count and its move agree
	log   func(format string, a ...any)
}

// New serves st, guarding the admin API with token, and logs each move with
// logf.
func New(st *release.Store, token string, logf func(format string, a ...any)) *Server {
	return &Server{store: st, token: token, log: logf}
}

// Handler is the server's routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ofrep/v1/evaluate/flags/{key}", s.evaluateOne)
	mux.HandleFunc("POST /ofrep/v1/evaluate/flags", s.evaluateAll)
	mux.HandleFunc("POST /v1/events", s.event)
	mux.HandleFunc("GET /v1/flags", s.admin(s.list))
	mux.HandleFunc("POST /v1/flags", s.admin(s.add))
	mux.HandleFunc("GET /v1/flags/{key}", s.admin(s.show))
	mux.HandleFunc("POST /v1/flags/{key}/widen", s.admin(s.widen))
	mux.HandleFunc("POST /v1/flags/{key}/off", s.admin(s.off))
	return mux
}

// evalContext is OFREP's evaluation context: a targeting key and attributes,
// of which this server reads one, internal.
type evalContext struct {
	Context map[string]any `json:"context"`
}

func (c evalContext) person() (key string, internal bool) {
	key, _ = c.Context["targetingKey"].(string)
	switch v := c.Context["internal"].(type) {
	case bool:
		internal = v
	case string:
		internal = v == "true"
	}
	return key, internal
}

// ofrepResult is one flag's OFREP answer, a value or an error.
type ofrepResult struct {
	Key          string         `json:"key"`
	Value        *bool          `json:"value,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Variant      string         `json:"variant,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
	ErrorCode    string         `json:"errorCode,omitempty"`
	ErrorDetails string         `json:"errorDetails,omitempty"`
}

func (s *Server) evaluateOne(w http.ResponseWriter, r *http.Request) {
	var c evalContext
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeJSON(w, http.StatusBadRequest, ofrepResult{Key: r.PathValue("key"), ErrorCode: "PARSE_ERROR", ErrorDetails: err.Error()})
		return
	}
	res, status := s.evaluate(r.Context(), r.PathValue("key"), c)
	writeJSON(w, status, res)
}

func (s *Server) evaluateAll(w http.ResponseWriter, r *http.Request) {
	var c evalContext
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"errorCode": "PARSE_ERROR", "errorDetails": err.Error()})
		return
	}
	flags, err := s.store.Flags(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"errorCode": "GENERAL", "errorDetails": err.Error()})
		return
	}
	out := []ofrepResult{}
	for _, f := range flags {
		res, _ := s.evaluate(r.Context(), f.Key, c)
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"flags": out})
}

// evaluate answers whether key is on for c's person, counts the exposure and
// judges the flag.
func (s *Server) evaluate(ctx context.Context, key string, c evalContext) (ofrepResult, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Flag(ctx, key)
	if errors.Is(err, release.ErrNotFound) {
		return ofrepResult{Key: key, ErrorCode: "FLAG_NOT_FOUND", ErrorDetails: "no flag " + key}, http.StatusNotFound
	}
	if err != nil {
		return ofrepResult{Key: key, ErrorCode: "GENERAL", ErrorDetails: err.Error()}, http.StatusInternalServerError
	}
	person, internal := c.person()
	if person == "" && release.NeedsTargetingKey(f.Rung) {
		return ofrepResult{Key: key, ErrorCode: "TARGETING_KEY_MISSING", ErrorDetails: "at " + f.Rung.String() + " the flag needs a targetingKey"}, http.StatusBadRequest
	}
	on := release.On(key, f.Rung, person, internal)
	if err := s.store.Count(ctx, f, release.Tally{Person: person, Value: on, Internal: internal, Exposures: 1}); err != nil {
		return ofrepResult{Key: key, ErrorCode: "GENERAL", ErrorDetails: err.Error()}, http.StatusInternalServerError
	}
	s.settle(ctx, f)
	variant := "off"
	if on {
		variant = "on"
	}
	return ofrepResult{Key: key, Value: &on, Reason: "TARGETING_MATCH", Variant: variant,
		Metadata: map[string]any{"rung": f.Rung.String()}}, http.StatusOK
}

// eventIn is an app's report that someone hit an error or completed the
// work, with the value the flag gave them and the context they evaluated
// with.
type eventIn struct {
	Flag    string         `json:"flag"`
	Value   *bool          `json:"value"`
	Kind    string         `json:"kind"`
	Context map[string]any `json:"context"`
}

func (s *Server) event(w http.ResponseWriter, r *http.Request) {
	var in eventIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Flag == "" || in.Value == nil || (in.Kind != "error" && in.Kind != "success") {
		writeError(w, http.StatusBadRequest, `an event needs "flag", "value" (the flag's value the person got), "kind" ("error" or "success") and "context" (as evaluated)`)
		return
	}
	person, internal := evalContext{Context: in.Context}.person()
	t := release.Tally{Person: person, Value: *in.Value, Internal: internal, Errors: 1}
	if in.Kind == "success" {
		t.Errors, t.Successes = 0, 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Flag(r.Context(), in.Flag)
	if errors.Is(err, release.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no flag "+in.Flag)
		return
	}
	if err == nil {
		err = s.store.Count(r.Context(), f, t)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.settle(r.Context(), f)
	w.WriteHeader(http.StatusAccepted)
}

// settle judges f after a count: it rolls f back when a guardrail trips, and
// widens it when it is set to widen by itself, has earned it, hasn't fallen
// since a person last widened it, and the next rung isn't everyone. Called
// with s.mu held.
func (s *Server) settle(ctx context.Context, f release.Flag) {
	e, err := s.store.Evidence(ctx, f)
	if err != nil {
		s.log("judge %s: %v", f.Key, err)
		return
	}
	v := release.Judge(f.Rung, f.Policy, e)
	switch {
	case v.Trip:
		s.move(ctx, f, release.Move{Kind: release.RolledBack, From: f.Rung, To: release.Dark, By: "guardrail", Why: v.Why})
	case v.Earned && f.Auto && !f.Fallen:
		next, _ := f.Rung.Next()
		if next == release.Everyone {
			return
		}
		s.move(ctx, f, release.Move{Kind: release.Widened, From: f.Rung, To: next, By: "evidence", Why: v.Why})
	}
}

func (s *Server) move(ctx context.Context, f release.Flag, m release.Move) {
	if _, err := s.store.Move(ctx, f, m); err != nil {
		s.log("%s %s: %v", m.Kind, f.Key, err)
		return
	}
	s.log("%s %s %s from %s to %s: %s", m.By, m.Kind, f.Key, m.From, m.To, m.Why)
}

func (s *Server) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if s.token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "the admin API needs the server's token")
			return
		}
		h(w, r)
	}
}

// AddIn is a new flag: an idea's slug and its policy, Dwell in seconds.
type AddIn struct {
	Key         string  `json:"key"`
	Bar         int     `json:"bar"`
	InternalBar int     `json:"internalBar"`
	Margin      float64 `json:"margin"`
	Dwell       int     `json:"dwell"`
	Auto        bool    `json:"auto"`
	By          string  `json:"by"`
}

func (s *Server) add(w http.ResponseWriter, r *http.Request) {
	var in AddIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if in.Key == "" || in.Bar < 1 || in.InternalBar < 1 || in.Margin < 0 || in.Margin >= 1 || in.Dwell < 0 {
		writeError(w, http.StatusBadRequest, "a flag needs a key, bars of at least 1, a margin from 0 up to 1 and a dwell of 0 or more seconds")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Add(r.Context(), in.Key, release.Policy{Bar: in.Bar, InternalBar: in.InternalBar, Margin: in.Margin, Dwell: time.Duration(in.Dwell) * time.Second}, in.Auto, in.By)
	if errors.Is(err, release.ErrExists) {
		writeError(w, http.StatusConflict, in.Key+" already has a flag")
		return
	}
	s.reply(w, r.Context(), f, err)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	flags, err := s.store.Flags(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []View{}
	for _, f := range flags {
		v, err := s.view(r.Context(), f, false)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) show(w http.ResponseWriter, r *http.Request) {
	f, err := s.store.Flag(r.Context(), r.PathValue("key"))
	s.reply(w, r.Context(), f, err)
}

// ByIn says who asks, and why for turning off.
type ByIn struct {
	By  string `json:"by"`
	Why string `json:"why"`
}

// widen is a person's widen: it moves the flag one rung only when the
// evidence has earned it, and is how a fallen flag climbs again.
func (s *Server) widen(w http.ResponseWriter, r *http.Request) {
	var in ByIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.By == "" {
		writeError(w, http.StatusBadRequest, `widen needs "by"`)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Flag(r.Context(), r.PathValue("key"))
	if err != nil {
		s.reply(w, r.Context(), f, err)
		return
	}
	e, err := s.store.Evidence(r.Context(), f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	v := release.Judge(f.Rung, f.Policy, e)
	next, ok := f.Rung.Next()
	if !ok || !v.Earned {
		writeError(w, http.StatusConflict, fmt.Sprintf("%s stays at %s: not earned yet, %s", f.Key, f.Rung, v.Why))
		return
	}
	f, err = s.store.Move(r.Context(), f, release.Move{Kind: release.Widened, From: f.Rung, To: next, By: in.By, Why: v.Why})
	s.reply(w, r.Context(), f, err)
}

func (s *Server) off(w http.ResponseWriter, r *http.Request) {
	var in ByIn
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.By == "" || in.Why == "" {
		writeError(w, http.StatusBadRequest, `off needs "by" and "why"`)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.store.Flag(r.Context(), r.PathValue("key"))
	if err == nil {
		f, err = s.store.Move(r.Context(), f, release.Move{Kind: release.TurnedOff, From: f.Rung, To: release.Dark, By: in.By, Why: in.Why})
	}
	s.reply(w, r.Context(), f, err)
}

func (s *Server) reply(w http.ResponseWriter, ctx context.Context, f release.Flag, err error) {
	if errors.Is(err, release.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such flag")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	v, err := s.view(ctx, f, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
