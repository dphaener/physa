// Package drive drives an opted-in pursuit's plan: once a person or an agent's
// session has turned the loop on for a pursuit, the engine starts a run for
// each change the plan allows and never a second one, records a change as
// landed when version control shows it on the default branch, records a change
// whose PR was closed without merging as abandoned and asks a person, and
// never merges: it only reads the forge, and people keep the merge.
//
// A per-pursuit timer ticks while the pursuit is driven and active; each tick
// writes at most one look, an intent that reads version control, the forge,
// the harness binding and the slots with no transaction open
// (internal/state/drive/look). The look's record then lands, stores, decides
// (internal/state/drive/decide) and starts in one transaction, from the
// store's own latest state, so two looks can never both start a change. A
// pursuit nobody opted in is never driven.
package drive
