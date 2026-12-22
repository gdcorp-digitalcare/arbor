// Package script is the Sobek host for app bundles: it loads a bundle
// (manifest + compiled JS artifact), and implements domain.Behavior by
// evaluating the bundle in a fresh sandbox per activation, binding the hook
// ctx of docs/model.md §6 to host functions, and turning the effects a hook
// stages into a domain.Step.
//
// The sandbox has nothing ambient (no fetch, fs, timers, console): the only
// ways out are the host object the loader builds and the host modules a
// bundle imports from arbor:* (modules.go), which are linked while the
// bundle evaluates. Hooks are async; an event loop owned by the goroutine
// driving the VM (evloop.go) settles the promises host operations return,
// which run on their own goroutines, all at once (bridge.go). Every VM entry
// runs under a wall-clock deadline enforced through the VM interrupt; host
// operations run under the step's ctx.
//
// The model loop is not here. Agents with instructions hand their batch and
// tool list to an optional LoopRunner (the ADK adapter, later) through the
// "loop" host op, so the bundle's turn middleware can wrap it; without a
// runner the step journals a note so the seam is visible. The runner's tool
// calls come back into the sandbox through the same event loop.
package script
