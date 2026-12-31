// The program of golang/go#84367: it exits with 1 when the compiler made two variables
// share memory while both are in use. check.sh builds it like a release.
package main

import (
	"os"

	"github.com/seunggabi/claude-dashboard/.github/mergelocals/wrong"
)

func main() {
	if x, y := wrong.F(1, 0, 0); x != 1 || y != 2 {
		println("the compiler makes wrong code: got", x, y, "instead of 1 2")
		os.Exit(1)
	}
}
