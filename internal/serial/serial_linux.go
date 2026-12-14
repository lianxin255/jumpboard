//go:build linux

package serial

import "golang.org/x/sys/unix"

var devicePatterns = [...]string{"/dev/ttyS*", "/dev/ttyUSB*", "/dev/ttyACM*", "/dev/ttyAMA*"}

const (
	extraOpenFlags = unix.O_CLOEXEC
	getTermios     = unix.TCGETS
	setTermios     = unix.TCSETS
)

func setSpeed(t *unix.Termios, rate int) {
	if b, ok := baudIndex(rate); ok {
		t.Cflag &^= unix.CBAUD
		t.Cflag |= b
	}
}

func baudIndex(rate int) (uint32, bool) {
	for b, r := range map[uint32]int{
		unix.B9600: 9600, unix.B19200: 19200, unix.B38400: 38400,
		unix.B57600: 57600, unix.B115200: 115200, unix.B230400: 230400,
	} {
		if r == rate {
			return b, true
		}
	}
	return 0, false
}
