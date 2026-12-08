//go:build !windows

package engine

import "syscall"

// propStarvedErrnos are what a machine out of local ports or sockets says
// through the bind or dial that ran out, for propStarved.
var propStarvedErrnos = []error{
	syscall.EADDRNOTAVAIL,
	syscall.EADDRINUSE,
	syscall.EMFILE,
	syscall.ENFILE,
}
