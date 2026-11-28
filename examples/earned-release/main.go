// Command checkout is a test app for physa release: people check out, and a
// flag decides who gets the new checkout. It evaluates the flag through the
// OpenFeature Go SDK and its OFREP provider, unchanged, and reports each
// person's error or completed checkout to the release server's events.
//
//	go run . -flag new-checkout -people 500           # a healthy new checkout
//	go run . -flag new-checkout -people 500 -bug 0.3  # one that fails loudly
//	go run . -flag new-checkout -people 500 -quiet    # one that fails silently
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"time"

	"github.com/open-feature/go-sdk-contrib/providers/ofrep"
	"github.com/open-feature/go-sdk/openfeature"
)

func main() {
	server := flag.String("server", "http://127.0.0.1:7533", "the release server")
	key := flag.String("flag", "new-checkout", "the idea's flag")
	people := flag.Int("people", 200, "how many people check out")
	from := flag.Int("from", 0, "the first person's number, so runs can bring new people")
	internal := flag.Bool("internal", false, "the people are the team")
	bug := flag.Float64("bug", 0, "the share of people the new checkout fails for, with an error")
	quiet := flag.Bool("quiet", false, "the new checkout fails silently: no error, no completed checkout")
	base := flag.Float64("base", 0.01, "the share of people the old checkout fails for")
	flag.Parse()

	if err := openfeature.SetProviderAndWait(ofrep.NewProvider(*server, ofrep.WithTimeout(5*time.Second))); err != nil {
		fmt.Fprintln(os.Stderr, "checkout:", err)
		os.Exit(1)
	}
	client := openfeature.NewClient("checkout")
	ctx := context.Background()
	var on, off, errs, done int
	for i := *from; i < *from+*people; i++ {
		person := fmt.Sprintf("person-%d", i)
		ec := openfeature.NewEvaluationContext(person, map[string]any{"internal": *internal})
		value, err := client.BooleanValue(ctx, *key, false, ec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "checkout: %s: %v (the old checkout runs)\n", person, err)
		}
		kind := "success"
		if value {
			on++
			switch {
			case chance(person, "new") < *bug:
				kind = "error"
			case *quiet:
				kind = ""
			}
		} else {
			off++
			if chance(person, "old") < *base {
				kind = "error"
			}
		}
		switch kind {
		case "error":
			errs++
		case "success":
			done++
		default:
			continue
		}
		if err := report(*server, *key, value, kind, person, *internal); err != nil {
			fmt.Fprintln(os.Stderr, "checkout:", err)
			os.Exit(1)
		}
	}
	fmt.Printf("%d people: %d got the new checkout, %d the old; %d errors, %d completed\n", *people, on, off, errs, done)
}

// chance is a person's fixed draw, 0 to 1, for what.
func chance(person, what string) float64 {
	h := fnv.New32a()
	h.Write([]byte(person + "/" + what))
	return float64(h.Sum32()%10000) / 10000
}

func report(server, key string, value bool, kind, person string, internal bool) error {
	b, _ := json.Marshal(map[string]any{"flag": key, "value": value, "kind": kind,
		"context": map[string]any{"targetingKey": person, "internal": internal}})
	resp, err := http.Post(server+"/v1/events", "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("event: %s", resp.Status)
	}
	return nil
}
