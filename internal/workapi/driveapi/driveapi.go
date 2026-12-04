// Package driveapi is the engine's API for the loop: pursuit.drive turns the
// loop on for one opted-in pursuit, and pursuit.again is a person's answer for
// a change the loop holds for them. It only converts and calls
// internal/state/drive, which holds the loop; it never merges.
package driveapi

import (
	"context"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/state/drive"
	staterun "github.com/dphaener/physa/internal/state/run"
	"github.com/dphaener/physa/internal/state/work"
)

func stamp(s drive.Status) string {
	if s.At.IsZero() {
		return ""
	}
	return s.At.UTC().Format(time.RFC3339)
}

// out converts a pursuit as the loop sees it to the wire type. Changes is
// never nil, so it is [] in JSON.
func out(s drive.Status) client.DriveOut {
	o := client.DriveOut{Pursuit: s.Pursuit, Driven: s.Driven, By: s.By, At: stamp(s), Already: s.Already, Changes: []client.DriveChangeOut{}}
	for _, c := range s.Changes {
		o.Changes = append(o.Changes, client.DriveChangeOut{Change: c.Name, State: c.State, Reason: c.Reason})
	}
	return o
}

// Methods returns pursuit.drive and pursuit.again. where opens a repo's state
// and finds its root, replying bad_request for a repo the engine cannot
// serve. name names the person running Physa on this machine, as the CLI
// names them, for a root; "" when none can be had. bind loads a root's
// harness binding as run.start does, replying bad_request when no run can
// start from it, or the engine's own error when it runs no loop. refused
// turns a store's refusal into bad_request and leaves faults as they are.
func Methods(where func(ctx context.Context, repo string) (work.Submitter, string, error), name func(ctx context.Context, root string) string,
	bind func(root string) (staterun.StartIn, error), refused func(error) error) []api.Method {
	const (
		repo      = `"repo":"/home/me/code/shop"`
		driveJSON = `{"pursuit":"try-a-quiet-mode","driven":true,"by":"ann","at":"2026-11-22T10:00:00Z","already":false,"changes":[{"change":"quiet-flag","state":"running"},{"change":"quiet-docs","state":"held","reason":"after quiet-flag has not landed"}]}`
		onlyNotes = "Only a pursuit someone opted in is driven, and nothing is merged: the loop starts runs and reads the forge, and people keep the merge."
	)
	// who is the person given, else the one named on this machine.
	who := func(ctx context.Context, person, root, what string) (string, error) {
		if person != "" {
			return person, nil
		}
		if person = name(ctx, root); person == "" {
			return "", &api.Error{Code: api.CodeBadRequest, Message: "the person is missing, and no person could be named to " + what}
		}
		return person, nil
	}
	return []api.Method{
		api.Define("pursuit.drive", "Turns the loop on for an active pursuit with a plan: the engine starts a run for each change the plan allows, within the machine's slots.",
			[]string{onlyNotes,
				"The repo needs a harness binding (.physa/harness.toml) of level 1 or more, as run.start does; with none, or one with problems, it replies bad_request and turns nothing on. A pursuit that is unknown, done, stopped or has no plan replies bad_request naming why.",
				"Left out, the person is named as the CLI names them; when none can be had it replies bad_request. An agent's session may turn the loop on, named as \"<agent> session, on behalf of <person>\".",
				"A pursuit already driven writes nothing and replies with already true. The loop goes on until every change has landed or the pursuit is stopped.",
				"A change is held while its after changes have not landed, while it has an unended run or an open PR from an earlier run, and when its PR was closed without merging or its last run ended without a PR, until a person answers with pursuit.again."},
			`{`+repo+`,"pursuit":"try-a-quiet-mode","person":"ann"}`, driveJSON,
			func(ctx context.Context, _ *api.Conn, in client.DriveIn) (client.DriveOut, error) {
				st, root, err := where(ctx, in.Repo)
				if err != nil {
					return client.DriveOut{}, err
				}
				if _, err := bind(root); err != nil {
					return client.DriveOut{}, err
				}
				by, err := who(ctx, in.Person, root, "turn the loop on")
				if err != nil {
					return client.DriveOut{}, err
				}
				s, err := drive.Drive(ctx, st, drive.DriveIn{Pursuit: in.Pursuit, By: by})
				return out(s), refused(err)
			}),
		api.Define("pursuit.again", "Answers for a change the loop holds for a person: the next look may start a new run of it.",
			[]string{onlyNotes,
				"Only a person answers: the CLI refuses inside an agent's session. Left out, the person is named as the CLI names them; when none can be had it replies bad_request.",
				"It ends the change's open abandoned Needs you items with who answered and starts nothing itself; the loop's next look does.",
				"A pursuit that is unknown or not driven, a change not in its plan and a change not waiting on a person (its PR was not closed without merging, and its last run did not end without a PR) reply bad_request naming why."},
			`{`+repo+`,"pursuit":"try-a-quiet-mode","change":"quiet-flag","person":"ann"}`,
			`{"pursuit":"try-a-quiet-mode","driven":true,"by":"ann","at":"2026-11-22T10:00:00Z","already":false,"changes":[{"change":"quiet-flag","state":"ready"}]}`,
			func(ctx context.Context, _ *api.Conn, in client.AgainIn) (client.DriveOut, error) {
				st, root, err := where(ctx, in.Repo)
				if err != nil {
					return client.DriveOut{}, err
				}
				by, err := who(ctx, in.Person, root, "answer for the change")
				if err != nil {
					return client.DriveOut{}, err
				}
				s, err := drive.Again(ctx, st, drive.AgainIn{Pursuit: in.Pursuit, Change: in.Change, By: by})
				return out(s), refused(err)
			}),
	}
}
