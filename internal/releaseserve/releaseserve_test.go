package releaseserve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dphaener/physa/internal/release"
)

type harness struct {
	t *testing.T
	h http.Handler
}

func start(t *testing.T) *harness {
	t.Helper()
	st, err := release.Open(context.Background(), filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &harness{t, New(st, "tok", func(string, ...any) {}).Handler()}
}

func (h *harness) do(method, path, token string, in any) (int, map[string]any) {
	h.t.Helper()
	b, _ := json.Marshal(in)
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&out)
	return rec.Code, out
}

// behaviour is how people do with one value of the flag: every errEvery-th
// person hits an error (0 for none), and the rest complete the work unless
// quiet, a failure that reports nothing.
type behaviour struct {
	errEvery int
	quiet    bool
}

var healthy = behaviour{errEvery: 50}

// traffic sends people from..from+n through the flag, each evaluating once
// and reporting an error or a completion as on or off says.
func (h *harness) traffic(key string, from, n int, internal bool, on, off behaviour) {
	h.t.Helper()
	for i := from; i < from+n; i++ {
		ctx := map[string]any{"targetingKey": fmt.Sprintf("u%d", i), "internal": internal}
		code, res := h.do(http.MethodPost, "/ofrep/v1/evaluate/flags/"+key, "", map[string]any{"context": ctx})
		if code != http.StatusOK {
			h.t.Fatalf("evaluate: %d %v", code, res)
		}
		value := res["value"] == true
		b := off
		if value {
			b = on
		}
		kind := "success"
		switch {
		case b.errEvery > 0 && i%b.errEvery == 0:
			kind = "error"
		case b.quiet:
			continue
		}
		if code, _ := h.do(http.MethodPost, "/v1/events", "", map[string]any{"flag": key, "value": value, "kind": kind, "context": ctx}); code != http.StatusAccepted {
			h.t.Fatalf("event: %d", code)
		}
	}
}

// team is ten internal people each using the flag ten times.
func (h *harness) team(key string) {
	h.t.Helper()
	for range 10 {
		h.traffic(key, 0, 10, true, healthy, healthy)
	}
}

func (h *harness) add(key string, auto bool) {
	h.t.Helper()
	if code, res := h.do(http.MethodPost, "/v1/flags", "tok", AddIn{Key: key, Bar: 30, InternalBar: 5, Margin: 0.02, Auto: auto, By: "dana"}); code != http.StatusOK {
		h.t.Fatalf("add: %d %v", code, res)
	}
}

func (h *harness) rung(key string) string {
	h.t.Helper()
	_, v := h.do(http.MethodGet, "/v1/flags/"+key, "tok", nil)
	r, _ := v["rung"].(string)
	return r
}

func TestAdminNeedsToken(t *testing.T) {
	t.Parallel()
	h := start(t)
	if code, _ := h.do(http.MethodGet, "/v1/flags", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _ := h.do(http.MethodGet, "/v1/flags", "wrong", nil); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
}

func TestOFREP(t *testing.T) {
	t.Parallel()
	h := start(t)
	if code, res := h.do(http.MethodPost, "/ofrep/v1/evaluate/flags/nope", "", map[string]any{"context": map[string]any{}}); code != http.StatusNotFound || res["errorCode"] != "FLAG_NOT_FOUND" {
		t.Fatalf("missing flag: %d %v", code, res)
	}
	h.add("checkout", false)
	code, res := h.do(http.MethodPost, "/ofrep/v1/evaluate/flags/checkout", "", map[string]any{"context": map[string]any{"targetingKey": "u1"}})
	if code != http.StatusOK || res["value"] != false || res["variant"] != "off" {
		t.Fatalf("dark flag: %d %v", code, res)
	}
	code, res = h.do(http.MethodPost, "/ofrep/v1/evaluate/flags", "", map[string]any{"context": map[string]any{"targetingKey": "u1"}})
	if flags, _ := res["flags"].([]any); code != http.StatusOK || len(flags) != 1 {
		t.Fatalf("bulk: %d %v", code, res)
	}
	if code, _ := h.do(http.MethodPost, "/v1/events", "", map[string]any{"flag": "checkout", "value": true, "kind": "crash"}); code != http.StatusBadRequest {
		t.Fatalf("an unknown kind: %d", code)
	}
}

// A good idea set to widen by itself climbs to 50% on evidence alone, and
// a person takes it to everyone.
func TestGoodIdeaEarnsItsWay(t *testing.T) {
	t.Parallel()
	if raceEnabled {
		t.Skip("six thousand people through the pure-Go SQLite driver take minutes under -race; TestConcurrentReports covers the locking")
	}
	h := start(t)
	h.add("checkout", true)
	h.team("checkout") // the team, while dark
	if r := h.rung("checkout"); r != "internal" {
		t.Fatalf("after the baseline: %s", r)
	}
	h.team("checkout")
	if r := h.rung("checkout"); r != "5%" {
		t.Fatalf("after the team: %s", r)
	}
	h.traffic("checkout", 1000, 6000, false, healthy, healthy)
	if r := h.rung("checkout"); r != "50%" {
		_, v := h.do(http.MethodGet, "/v1/flags/checkout", "tok", nil)
		t.Fatalf("after good traffic: %s, want 50%%, since the server stops short of everyone; moves %v", r, v["moves"])
	}
	if code, res := h.do(http.MethodPost, "/v1/flags/checkout/widen", "tok", ByIn{By: "dana"}); code != http.StatusOK || res["rung"] != "everyone" {
		t.Fatalf("a person's widen to everyone: %d %v", code, res)
	}
}

// A loud failure goes dark at its first rung with enough evidence, and stays
// dark: the server never widens a fallen flag by itself.
func TestLoudFailureRollsBack(t *testing.T) {
	t.Parallel()
	h := start(t)
	h.add("checkout", true)
	h.team("checkout")
	h.traffic("checkout", 0, 100, true, behaviour{errEvery: 3}, healthy) // a third of the team hits an error
	_, v := h.do(http.MethodGet, "/v1/flags/checkout", "tok", nil)
	if v["rung"] != "dark" || v["fallen"] != true {
		t.Fatalf("after bad traffic: %v", v)
	}
	h.traffic("checkout", 100, 20, true, healthy, healthy)
	if r := h.rung("checkout"); r != "dark" {
		t.Fatalf("a fallen flag climbed by itself: %s", r)
	}
	moves, _ := v["moves"].([]any)
	last, _ := moves[len(moves)-1].(map[string]any)
	if last["kind"] != release.RolledBack || last["by"] != "guardrail" {
		t.Fatalf("last move %v", last)
	}
}

// A quiet failure, one that errs nothing but stops the work, goes dark too.
func TestQuietFailureRollsBack(t *testing.T) {
	t.Parallel()
	h := start(t)
	h.add("checkout", true)
	h.team("checkout")
	h.team("checkout")
	h.traffic("checkout", 1000, 2000, false, behaviour{quiet: true}, healthy)
	if r := h.rung("checkout"); r != "dark" {
		t.Fatalf("a quiet failure stayed at %s", r)
	}
}

// A person's widen is refused until earned, then moves one rung.
func TestPersonWidensOnlyWhenEarned(t *testing.T) {
	t.Parallel()
	h := start(t)
	h.add("checkout", false)
	if code, res := h.do(http.MethodPost, "/v1/flags/checkout/widen", "tok", ByIn{By: "dana"}); code != http.StatusConflict {
		t.Fatalf("unearned widen: %d %v", code, res)
	}
	h.team("checkout")
	if r := h.rung("checkout"); r != "dark" {
		t.Fatalf("a flag with no --auto widened by itself: %s", r)
	}
	if code, res := h.do(http.MethodPost, "/v1/flags/checkout/widen", "tok", ByIn{By: "dana"}); code != http.StatusOK || res["rung"] != "internal" {
		t.Fatalf("earned widen: %d %v", code, res)
	}
	if code, res := h.do(http.MethodPost, "/v1/flags/checkout/off", "tok", ByIn{By: "dana", Why: "support calls"}); code != http.StatusOK || res["rung"] != "dark" {
		t.Fatalf("off: %d %v", code, res)
	}
}

// Reports from many people at once all count, and the flag's moves stay
// in order: run under -race, this checks the server's locking.
func TestConcurrentReports(t *testing.T) {
	t.Parallel()
	h := start(t)
	h.add("checkout", true)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 20 {
				ctx := map[string]any{"targetingKey": fmt.Sprintf("u%d-%d", g, i), "internal": true}
				_, res := h.do(http.MethodPost, "/ofrep/v1/evaluate/flags/checkout", "", map[string]any{"context": ctx})
				h.do(http.MethodPost, "/v1/events", "", map[string]any{"flag": "checkout", "value": res["value"] == true, "kind": "success", "context": ctx})
			}
		})
	}
	wg.Wait()
	_, v := h.do(http.MethodGet, "/v1/flags/checkout", "tok", nil)
	if v["rung"] != "internal" {
		t.Fatalf("after 160 healthy internal people: %v, want internal: %v", v["rung"], v["moves"])
	}
}
