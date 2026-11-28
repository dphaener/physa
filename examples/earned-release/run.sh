#!/usr/bin/env bash
# Three scenes of earned release against a real server, with the checkout app
# evaluating through OpenFeature's OFREP provider: a healthy idea that earns
# its way to 50% and is taken to everyone by a person, one that fails loudly,
# and one that fails silently. Run from the repo root: examples/earned-release/run.sh
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
trap 'kill "$server" 2>/dev/null || true; rm -rf "$work"' EXIT

export PHYSA_RELEASE_TOKEN=demo PHYSA_RELEASE_SERVER=http://127.0.0.1:7599
(cd "$root" && go build -o "$work/physa" ./cmd/physa)
(cd "$root/examples/earned-release" && go build -o "$work/checkout" .)
physa() { "$work/physa" "$@"; }
checkout() { "$work/checkout" -server "$PHYSA_RELEASE_SERVER" "$@"; }

physa release serve --db "$work/release.db" --addr 127.0.0.1:7599 >"$work/server.log" 2>&1 &
server=$!
for _ in $(seq 50); do curl -fs -o /dev/null -X POST -d '{}' "$PHYSA_RELEASE_SERVER/ofrep/v1/evaluate/flags" && break; sleep 0.1; done

# The team: ten people, each checking out ten times.
team() { for _ in $(seq 10); do checkout -internal -people 10 "$@" >/dev/null; done; }
policy=(--auto --bar 50 --internal-bar 5 --dwell 0s)

echo "== 1. A healthy new checkout"
physa release add new-checkout "${policy[@]}" >/dev/null
team -flag new-checkout                     # dark: the team builds its baseline
team -flag new-checkout                     # internal: the team uses it
checkout -flag new-checkout -people 6000 -from 1000
physa release status new-checkout
echo "-- the server stops at 50%; a person takes it the rest of the way"
physa release widen new-checkout | head -1

echo
echo "== 2. A new checkout that fails loudly for a third of people"
physa release add loud-checkout "${policy[@]}" >/dev/null
team -flag loud-checkout
team -flag loud-checkout -bug 0.33
physa release status loud-checkout
echo "-- the team keeps using the app; it stays dark until a person widens it again"
team -flag loud-checkout
physa release status loud-checkout | head -1

echo
echo "== 3. A new checkout that fails silently: no errors, but no one finishes"
physa release add quiet-checkout "${policy[@]}" >/dev/null
team -flag quiet-checkout
team -flag quiet-checkout
checkout -flag quiet-checkout -people 6000 -from 1000 -quiet
physa release status quiet-checkout

echo
echo "== All flags"
physa release status
echo
echo "== The server's log of moves"
grep -v listening "$work/server.log"
