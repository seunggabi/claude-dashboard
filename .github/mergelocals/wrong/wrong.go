// Package wrong is not the main package, so that it needs the flag for all packages.
package wrong

var stop bool

// F returns 1 and 2 for (1, 0, 0). The code is from golang/go#84367.
//
//go:noinline
func F(n, i, j int) (x, y int) {
	i &= 1
	j &= 1
	for range n {
		s := stop
		var a [2][2]int
		a[i][j] = 1
		if s {
			break
		}
		var b [2][2]int
		b[i][j] = 2
		x, y = a[0][0], b[0][0]
	}
	return x, y
}
