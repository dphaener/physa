// Package needsapi is the engine's API for Needs you: run.answer is a
// person's answer to a run's ask, and needs_you.list reads everything open in
// Needs you for a repo. It only converts and calls internal/state/needsyou,
// which keeps Needs you; nothing in it answers for a person.
package needsapi

import (
	"context"
	"time"

	"github.com/dphaener/physa/client"
	"github.com/dphaener/physa/client/run"
	"github.com/dphaener/physa/internal/api"
	"github.com/dphaener/physa/internal/state/needsyou"
	"github.com/dphaener/physa/internal/state/needsyou/list"
	"github.com/dphaener/physa/internal/state/work"
	"github.com/dphaener/physa/internal/workapi/runout"
)

// items converts the open items at the boundary; the list is never nil, so
// it is [] in JSON.
func items(its []list.Item) client.NeedsYouOut {
	out := client.NeedsYouOut{Items: []client.NeedsYouItem{}}
	for _, it := range its {
		out.Items = append(out.Items, client.NeedsYouItem{Kind: it.Kind, Person: it.Person, Pursuit: it.Pursuit, Change: it.Change, Run: it.Run, Ask: it.Ask,
			Text: it.Text, MadeBy: it.MadeBy, HowTo: it.HowTo, At: it.At.UTC().Format(time.RFC3339)})
	}
	return out
}

// Methods returns run.answer and needs_you.list. where opens a repo's state
// and finds its root, replying bad_request for a repo the engine cannot
// serve. name names the person running Physa on this machine, as the CLI
// names them, for a root; "" when none can be had. refused turns a store's
// refusal into bad_request and leaves faults as they are.
func Methods(where func(ctx context.Context, repo string) (work.Submitter, string, error), name func(ctx context.Context, root string) string,
	refused func(error) error) []api.Method {
	const repo = `"repo":"/home/me/code/shop"`
	return []api.Method{
		api.Define("run.answer", "Stores a person's answer to an ask of a run that has not ended, and gives it to the run as a file.",
			[]string{"Only a person answers, and Physa never answers for a person: the CLI refuses inside an agent's session and inside a run (PHYSA_RUN set). Left out, by is the person's name; when none can be had it replies bad_request.",
				"The answer is stored on the ask with who answered and when, the ask's Needs you item ends naming them, and the run is no longer blocked once its last open ask is answered.",
				"The answer is written as the file answer-<ask>.json in the run's directory, the one its spec file is in, for the harness to read. The bound asks command is not run.",
				"An unknown ask, an ask already answered (naming who answered and when), an ask of a run that has ended (naming how it ended) and an empty answer reply bad_request and store nothing."},
			`{`+repo+`,"ask":3,"answer":"Yes, hide warnings too.","by":"ann"}`,
			`{"run":1,"ask":3,"answer":"Yes, hide warnings too.","answered_by":"ann","answered_at":"2026-11-22T10:30:00Z","state":"working"}`,
			func(ctx context.Context, _ *api.Conn, in run.AnswerIn) (run.AnswerOut, error) {
				st, root, err := where(ctx, in.Repo)
				if err != nil {
					return run.AnswerOut{}, err
				}
				by := in.By
				if by == "" {
					if by = name(ctx, root); by == "" {
						return run.AnswerOut{}, &api.Error{Code: api.CodeBadRequest, Message: "the by is missing, and no person could be named to answer the ask"}
					}
				}
				a, err := needsyou.Answer(ctx, st, needsyou.AnswerIn{Ask: in.Ask, Text: in.Answer, By: by})
				return runout.Answer(a), refused(err)
			}),
		api.Define("needs_you.list", "Lists everything open in Needs you in this repo's store, newest first.",
			[]string{"Items are asks waiting for an answer, stalled runs, runs ended in error, runs whose PR was closed without merging, and a pursuit's appetite notice and circuit breaker, each with the person it waits on.",
				"The calls of runs that have not ended are listed too, as kind call, labelled with who made them: the harness of the run, on behalf of the person. A call leaves the list when its run ends and stays on the run's record.",
				"It reads this repo's store only, records nothing and adds no event. items is [] when nothing is open."},
			`{`+repo+`}`,
			`{"items":[{"kind":"call","person":"ann","pursuit":"try-a-quiet-mode","change":"quiet-flag","run":1,"text":"hide warnings too: the flag's name says quiet","made_by":"the harness of run 1, on behalf of ann","at":"2026-11-22T10:20:00Z"},`+
				`{"kind":"ask","person":"ann","pursuit":"try-a-quiet-mode","change":"quiet-flag","run":1,"ask":3,"text":"Should quiet also hide warnings?","how_to":"physa run answer 3 <text>","at":"2026-11-22T10:10:00Z"}]}`,
			func(ctx context.Context, _ *api.Conn, in client.NeedsYouIn) (client.NeedsYouOut, error) {
				st, _, err := where(ctx, in.Repo)
				if err != nil {
					return client.NeedsYouOut{}, err
				}
				its, err := list.Open(ctx, st)
				return items(its), refused(err)
			}),
	}
}
