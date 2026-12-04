// Package runs starts one run's process in a pty the engine owns, supervises
// it to its end and stops it. A Supervisor holds an engine's live processes
// in memory. Its start intent writes the run's spec file and starts the bound
// start command, never a second time for a run; its loop turns the OSC 7501
// states the process reports into the run's state and asks the harness for
// the run's result, which ends the run; its watch timer keeps the engine up
// while a run has not ended, and ends as error a run whose engine stopped.
// Every write to a run goes through internal/state/run.
package runs
