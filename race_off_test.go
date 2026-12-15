//go:build !race

package jsroutes

// raceOn reports whether the race detector is enabled. It slows code
// several times, so timing checks are skipped.
const raceOn = false
