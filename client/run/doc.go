// Package run holds the input and output types of the engine's run methods (run.create, run.start, run.stop, run.result, run.state, run.outcome, run.ask, run.call, run.finding, run.show and run.answer), for harnesses and other programs outside Physa's module that report on a run through client.
//
// It imports nothing. The engine types its run methods with these same types,
// so a change to one is a change to the other.
package run
