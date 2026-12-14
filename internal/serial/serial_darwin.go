//go:build darwin

package serial

import "golang.org/x/sys/unix"

var devicePatterns = [...]string{"/dev/cu.*"}

const (
	extraOpenFlags = 0
	getTermios     = unix.TIOCGETA
	setTermios     = unix.TIOCSETA
)

func setSpeed(t *unix.Termios, rate int) {
	t.Ispeed, t.Ospeed = uint64(rate), uint64(rate)
}
