// Package releasecli is the release command group: serve runs the release
// server next to production, and add, status, widen and off manage its flags
// through the server's admin API, from anywhere that can reach it. Each flag
// is an idea's, keyed by its slug. It is an experiment: the simplest earned
// release that works, with no link yet to the engine's ideas or evidence.
package releasecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dphaener/physa/internal/agentenv"
	"github.com/dphaener/physa/internal/command"
	"github.com/dphaener/physa/internal/ideacli"
	"github.com/dphaener/physa/internal/proc"
	"github.com/dphaener/physa/internal/release"
	"github.com/dphaener/physa/internal/releaseserve"
)

// DefaultServer is where the commands look for the server when neither
// --server nor PHYSA_RELEASE_SERVER says.
const DefaultServer = "http://127.0.0.1:7533"

// Command returns the release group for the process st.
func Command(st proc.State) *cobra.Command {
	return command.New("release",
		"Earned release, as an experiment: an idea's code lands dark behind a flag, widens a rung at a time (dark, internal, 5%, 25%, 50%, everyone) only when its evidence has earned it, and goes dark at once when its errors rise or its completed work falls against people without it. "+
			"serve runs the server apps evaluate flags on through OpenFeature's OFREP; the other commands reach it at --server or PHYSA_RELEASE_SERVER with the token in PHYSA_RELEASE_TOKEN.",
		[]string{"physa release <serve|add|status|widen|off> [--help]"}, nil,
		serveCommand(st), addCommand(st), statusCommand(st), widenCommand(st), offCommand(st))
}

func serveCommand(st proc.State) *cobra.Command {
	var db, addr string
	return command.Declare(command.New("serve",
		"Run the release server: OFREP at /ofrep/v1, errors and completions at /v1/events, the admin API at /v1/flags behind PHYSA_RELEASE_TOKEN, all on one SQLite file.",
		[]string{"physa release serve [--db <file>] [--addr <host:port>]"},
		func(ctx context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) > 0 {
				return command.BadUsage
			}
			return serve(ctx, st, orDefault(db, "physa-release.db"), orDefault(addr, "127.0.0.1:7533"), stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			db, addr = "", ""
			ideacli.String(fs, "db", &db)
			ideacli.String(fs, "addr", &addr)
		})
}

func serve(ctx context.Context, st proc.State, db, addr string, stdout, stderr io.Writer) int {
	token := st.Getenv("PHYSA_RELEASE_TOKEN")
	if token == "" {
		fmt.Fprintln(stderr, "physa release serve: set PHYSA_RELEASE_TOKEN; the admin API needs it")
		return 2
	}
	store, err := release.Open(ctx, db)
	if err != nil {
		fmt.Fprintf(stderr, "physa release serve: %v\n", err)
		return 1
	}
	defer func() { _ = store.Close() }()
	logger := log.New(stdout, "", log.LstdFlags)
	srv := &http.Server{Handler: releaseserve.New(store, token, logger.Printf).Handler(), ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "physa release serve: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	logger.Printf("physa release serve: listening on %s, flags in %s", ln.Addr(), db)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "physa release serve: %v\n", err)
		return 1
	}
	return 0
}

func addCommand(st proc.State) *cobra.Command {
	var server, bar, internalBar, margin, dwell string
	var auto, asJSON bool
	return command.Declare(command.New("add",
		"Give an idea a flag. It lands dark: the idea's code is in production and reaches no one. --bar is the distinct people each rung needs, with the idea on and off, before it may widen (100 by default; set it higher where a mistake costs more), "+
			"--internal-bar the same for the internal rung (5), --margin how far its error and completion rates may run worse than without it (0.02, two points), --dwell the least time on each rung (1h), "+
			"and --auto lets the server widen it by itself when earned, up to 50%: reaching everyone always takes a person.",
		[]string{"physa release add <idea> [--bar N] [--internal-bar N] [--margin F] [--dwell D] [--auto] [--server <url>] [--json]"},
		func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) != 1 {
				return command.BadUsage
			}
			in := releaseserve.AddIn{Key: args[0], Bar: 100, InternalBar: 5, Margin: 0.02, Dwell: 3600, Auto: auto, By: who(st)}
			for _, b := range []struct {
				s string
				n *int
			}{{bar, &in.Bar}, {internalBar, &in.InternalBar}} {
				if b.s == "" {
					continue
				}
				n, err := strconv.Atoi(b.s)
				if err != nil || n < 1 {
					return command.BadUsage
				}
				*b.n = n
			}
			if dwell != "" {
				d, err := time.ParseDuration(dwell)
				if err != nil || d < 0 {
					return command.BadUsage
				}
				in.Dwell = int(d / time.Second)
			}
			if margin != "" {
				f, err := strconv.ParseFloat(margin, 64)
				if err != nil || f < 0 || f >= 1 {
					return command.BadUsage
				}
				in.Margin = f
			}
			return call(st, server, "add", http.MethodPost, "/v1/flags", in, asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			server, bar, internalBar, margin, dwell = "", "", "", "", ""
			ideacli.String(fs, "server", &server)
			ideacli.String(fs, "bar", &bar)
			ideacli.String(fs, "internal-bar", &internalBar)
			ideacli.String(fs, "dwell", &dwell)
			ideacli.String(fs, "margin", &margin)
			command.Switch(fs, "auto", &auto, "")
			ideacli.JSON(fs, &asJSON)
		})
}

func statusCommand(st proc.State) *cobra.Command {
	var server string
	var asJSON bool
	return command.Declare(command.New("status",
		"Show where each flag stands, or one flag with its moves: its rung, its evidence against the baseline, and whether it has earned the next rung.",
		[]string{"physa release status [<idea>] [--server <url>] [--json]"},
		func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			switch len(args) {
			case 0:
				return call(st, server, "status", http.MethodGet, "/v1/flags", nil, asJSON, stdout, stderr)
			case 1:
				return call(st, server, "status", http.MethodGet, "/v1/flags/"+args[0], nil, asJSON, stdout, stderr)
			}
			return command.BadUsage
		}),
		func(fs *pflag.FlagSet) {
			server = ""
			ideacli.String(fs, "server", &server)
			ideacli.JSON(fs, &asJSON)
		})
}

func widenCommand(st proc.State) *cobra.Command {
	var server string
	var asJSON bool
	return command.Declare(command.New("widen",
		"Widen an idea one rung. It refuses, saying why, unless the evidence has earned it; it is also how an idea climbs again after it went dark.",
		[]string{"physa release widen <idea> [--server <url>] [--json]"},
		func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) != 1 {
				return command.BadUsage
			}
			return call(st, server, "widen", http.MethodPost, "/v1/flags/"+args[0]+"/widen", releaseserve.ByIn{By: who(st)}, asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			server = ""
			ideacli.String(fs, "server", &server)
			ideacli.JSON(fs, &asJSON)
		})
}

func offCommand(st proc.State) *cobra.Command {
	var server, why string
	var asJSON bool
	return command.Declare(command.New("off",
		"Turn an idea dark at once, with the reason, which is kept.",
		[]string{"physa release off <idea> --why <text> [--server <url>] [--json]"},
		func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			if len(args) != 1 || why == "" {
				return command.BadUsage
			}
			return call(st, server, "off", http.MethodPost, "/v1/flags/"+args[0]+"/off", releaseserve.ByIn{By: who(st), Why: why}, asJSON, stdout, stderr)
		}),
		func(fs *pflag.FlagSet) {
			server, why = "", ""
			ideacli.String(fs, "server", &server)
			ideacli.String(fs, "why", &why)
			ideacli.JSON(fs, &asJSON)
		})
}

// who names the person asking, and the agent when one is asking for them.
func who(st proc.State) string {
	name := orDefault(st.Getenv("USER"), "someone")
	if agent, ok := agentenv.Detect(st.Getenv); ok {
		return agent + " for " + name
	}
	return name
}

// call sends one admin request and prints the flag or flags it answers with.
func call(st proc.State, server, name, method, path string, in any, asJSON bool, stdout, stderr io.Writer) int {
	base := strings.TrimRight(orDefault(server, orDefault(st.Getenv("PHYSA_RELEASE_SERVER"), DefaultServer)), "/")
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return failed(stderr, name, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		return failed(stderr, name, err)
	}
	req.Header.Set("Authorization", "Bearer "+st.Getenv("PHYSA_RELEASE_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return failed(stderr, name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return failed(stderr, name, err)
	}
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		if json.Unmarshal(raw, &e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		fmt.Fprintf(stderr, "physa release %s: %s\n", name, e.Error)
		if resp.StatusCode == http.StatusConflict {
			return 1
		}
		return 2
	}
	if asJSON {
		_, err := stdout.Write(raw)
		return ideacli.Written(stderr, "release "+name, err)
	}
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "[") {
		var vs []releaseserve.View
		if err := json.Unmarshal(raw, &vs); err != nil {
			return failed(stderr, name, err)
		}
		if len(vs) == 0 {
			fmt.Fprintln(stdout, "No flags.")
		}
		for _, v := range vs {
			fmt.Fprintln(stdout, line(v))
		}
		return 0
	}
	var v releaseserve.View
	if err := json.Unmarshal(raw, &v); err != nil {
		return failed(stderr, name, err)
	}
	fmt.Fprint(stdout, detail(v))
	return 0
}

// line is one flag in a sentence.
func line(v releaseserve.View) string {
	s := fmt.Sprintf("%-24s %-9s", v.Key, v.Rung)
	switch {
	case v.Next == "":
		s += " " + v.Why
	case v.Earned && v.Next == "everyone":
		s += fmt.Sprintf(" earned everyone, which takes a person: %s", v.Why)
	case v.Earned:
		s += fmt.Sprintf(" earned %s: %s", v.Next, v.Why)
	default:
		s += fmt.Sprintf(" not yet %s: %s", v.Next, v.Why)
	}
	if v.Fallen {
		s += " (went dark; a person widens it again)"
	}
	return s
}

func detail(v releaseserve.View) string {
	var b strings.Builder
	b.WriteString(line(v) + "\n")
	auto := "a person widens it"
	if v.Auto {
		auto = "the server widens it when earned, up to 50%"
	}
	fmt.Fprintf(&b, "  policy    %d people a rung (%d internal), at least %s a rung, margin %.1f points; %s\n", v.Bar, v.InternalBar, v.Dwell, v.Margin*100, auto)
	fmt.Fprintf(&b, "  on        %s\n", group(v.On))
	base := "without it, same time"
	switch {
	case v.Rung == "dark" || v.Rung == "internal":
		base = "internal people while dark"
	case v.Historic:
		base = "without it at 50%: no one is without it now"
	}
	fmt.Fprintf(&b, "  baseline  %s (%s)\n", group(v.Baseline), base)
	b.WriteString("  earned means no excess errors and no fewer completions across that many people; quieter failures go unseen\n")
	for _, m := range v.Moves {
		what := fmt.Sprintf("%s %s to %s", m.Kind, m.From, m.To)
		if m.From == m.To {
			what = fmt.Sprintf("%s, %s", m.Kind, m.To)
		}
		fmt.Fprintf(&b, "  %s  %s by %s: %s\n", m.At.Local().Format("2006-01-02 15:04:05"), what, m.By, m.Why)
	}
	return b.String()
}

func group(c releaseserve.CountView) string {
	return fmt.Sprintf("%d people, %d exposures, %d errors (%.1f%%), %d completions (%.1f%%)",
		c.Users, c.Exposures, c.Errors, c.ErrorRate*100, c.Successes, c.SuccessRate*100)
}

func failed(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, "physa release %s: %v\n", name, err)
	return 1
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
