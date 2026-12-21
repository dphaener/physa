package answerfile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dphaener/physa/internal/state"
	"github.com/dphaener/physa/internal/store"
)

var bg = context.Background()

func payload(store string) Payload {
	return Payload{Store: store, Run: 3, Ask: 7, Question: "which flag?", Answer: "the blue one", AnsweredBy: "darin", AnsweredAt: "2026-12-20T10:00:00Z"}
}

func intent(t *testing.T, p Payload) state.Intent {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return state.Intent{Kind: Kind, Payload: b}
}

func runDir(t *testing.T) (store, dir string) {
	t.Helper()
	store = t.TempDir()
	dir = Dir(store, 3)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return store, dir
}

func TestWritesTheFileWholeWithMode0600(t *testing.T) {
	store, dir := runDir(t)
	res, err := do(bg, intent(t, payload(store)))
	if err != nil || res != "" {
		t.Fatalf("do = %q, %v", res, err)
	}
	path := filepath.Join(dir, "answer-7.json")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"run\": 3,\n  \"ask\": 7,\n  \"question\": \"which flag?\",\n  \"answer\": \"the blue one\",\n  \"answered_by\": \"darin\",\n  \"answered_at\": \"2026-12-20T10:00:00Z\"\n}\n"
	if string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestRepeatLeavesTheSameFileAndNoTemporary(t *testing.T) {
	store, dir := runDir(t)
	in := intent(t, payload(store))
	for range 2 {
		if _, err := do(bg, in); err != nil {
			t.Fatal(err)
		}
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 1 || es[0].Name() != Name(7) {
		t.Fatalf("directory holds %v", es)
	}
}

func TestMissingDirectoryIsDoneAndStaysMissing(t *testing.T) {
	store := t.TempDir()
	res, err := do(bg, intent(t, payload(store)))
	if err != nil || res != NoDirectory {
		t.Fatalf("do = %q, %v; want %q and no error", res, err, NoDirectory)
	}
	if _, err := os.Stat(Dir(store, 3)); !os.IsNotExist(err) {
		t.Fatalf("the run's directory exists afterwards: %v", err)
	}
}

func TestDirectoryThatIsAFileIsAnError(t *testing.T) {
	store := t.TempDir()
	if err := os.MkdirAll(filepath.Join(store, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Dir(store, 3), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := do(bg, intent(t, payload(store))); err == nil {
		t.Fatal("want an error for a run directory that is a file")
	}
}

func TestCheckRefusals(t *testing.T) {
	good := payload("/s")
	for name, mod := range map[string]func(*Payload){
		"store":       func(p *Payload) { p.Store = "" },
		"run":         func(p *Payload) { p.Run = 0 },
		"ask":         func(p *Payload) { p.Ask = 0 },
		"answer":      func(p *Payload) { p.Answer = "" },
		"answered_by": func(p *Payload) { p.AnsweredBy = "" },
		"answered_at": func(p *Payload) { p.AnsweredAt = "" },
	} {
		p := good
		mod(&p)
		b, _ := json.Marshal(p)
		if err := check(b); err == nil {
			t.Errorf("a payload with no %s was accepted", name)
		}
	}
	b, _ := json.Marshal(good)
	if err := check(b); err != nil {
		t.Fatal(err)
	}
}

func TestKindsRegisterWithState(t *testing.T) {
	st, err := store.Open(bg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := state.Open(st, state.Options{StoreDir: t.TempDir(), Intents: Kinds()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(bg); err != nil {
		t.Fatal(err)
	}
	if ks := Kinds(); len(ks) != 1 || ks[0].Name != Kind || ks[0].Repeat == "" {
		t.Fatalf("kinds = %+v", ks)
	}
}
