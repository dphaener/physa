// Package answerfile writes a person's answer to an ask as one file in the
// run's directory, whole or not at all, for the harness to read. It never
// makes that directory and never brings it back: a run whose directory is
// gone has no one left to read the answer, and the intent is done. It runs no
// command, so the bound asks command is never run to deliver an answer.
package answerfile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/dphaener/physa/internal/state"
)

// Kind is the intent that writes one answer's file.
const Kind = "run.answer"

// NoDirectory is the result of a carrying out that found no run directory.
const NoDirectory = "no run directory"

// Dir is the run's directory, the one that holds its spec file: the one place
// that says where it is.
func Dir(store string, run int64) string {
	return filepath.Join(store, "runs", strconv.FormatInt(run, 10))
}

// Name is the file's name in the run's directory: one file per ask.
func Name(ask int64) string { return "answer-" + strconv.FormatInt(ask, 10) + ".json" }

// Payload holds everything the file needs, so carrying it out reads no store.
// AnsweredAt is RFC 3339, in UTC.
type Payload struct {
	Store      string `json:"store"`
	Run        int64  `json:"run"`
	Ask        int64  `json:"ask"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	AnsweredBy string `json:"answered_by"`
	AnsweredAt string `json:"answered_at"`
}

// File is the JSON the harness reads.
type File struct {
	Run        int64  `json:"run"`
	Ask        int64  `json:"ask"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	AnsweredBy string `json:"answered_by"`
	AnsweredAt string `json:"answered_at"`
}

// Kinds returns the one intent kind, to pass in state.Options.
func Kinds() []state.IntentKind {
	return []state.IntentKind{{
		Name:   Kind,
		Repeat: "The same answer is written to the same name by a rename, so a repeat leaves the same file.",
		Check:  check,
		Do:     do,
	}}
}

func check(payload json.RawMessage) error {
	var p Payload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.Store == "" || p.Run <= 0 || p.Ask <= 0 || p.Answer == "" || p.AnsweredBy == "" || p.AnsweredAt == "" {
		return errors.New("an answer's file needs the store directory, the run, the ask, the answer, who answered and when")
	}
	return nil
}

func do(_ context.Context, in state.Intent) (string, error) {
	var p Payload
	if err := json.Unmarshal(in.Payload, &p); err != nil {
		return "", err
	}
	dir := Dir(p.Store, p.Run)
	if fi, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return NoDirectory, nil
	} else if err != nil {
		return "", err
	} else if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	body, err := json.MarshalIndent(File{Run: p.Run, Ask: p.Ask, Question: p.Question, Answer: p.Answer, AnsweredBy: p.AnsweredBy, AnsweredAt: p.AnsweredAt}, "", "  ")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".answer-*.tmp")
	if errors.Is(err, fs.ErrNotExist) {
		return NoDirectory, nil
	} else if err != nil {
		return "", err
	}
	_, err = tmp.Write(append(body, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, Name(p.Ask)))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		if errors.Is(err, fs.ErrNotExist) {
			return NoDirectory, nil
		}
		return "", err
	}
	return "", nil
}
