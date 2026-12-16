//go:build !race

package fetch

// raceOn reports whether the race detector is enabled. It slows code
// several times, so a timing check only catches a hang under it.
const raceOn = false
