// Package runs starts one run's process in a pty the engine owns, supervises
// it to its end and stops it. A Supervisor holds an engine's live processes
// in memory. Its start intent writes the run's spec file and starts the bound
// start command, never a second time for a run; its loop turns the OSC 7501
// states the process reports into the run's state and asks the harness for
// the run's result, which ends the run; its watch timer keeps the engine up
// while a run has not ended, ends as error a run whose engine stopped, and
// checks each run it holds for a stall, with the time the run's process last
// wrote to its terminal, which the supervisor keeps in memory and never
// stores. Every write to a run goes through internal/state/needsyou, so an
// ask, a stall and an end in error reach Needs you whichever path wrote them.
package runs
