//go:build windows

package engine

import "golang.org/x/sys/windows"

// propStarvedErrnos are what a machine out of local ports or sockets says
// through the bind or dial that ran out, for propStarved. Windows says it as
// Winsock codes: its syscall.EADDRINUSE and the rest are values of Go's own
// that the kernel never returns, so matching those missed every real case.
// WSAENOBUFS stands in for ENFILE, which Winsock has no code for: it is what
// a machine out of socket memory answers.
var propStarvedErrnos = []error{
	windows.WSAEADDRNOTAVAIL,
	windows.WSAEADDRINUSE,
	windows.WSAEMFILE,
	windows.WSAENOBUFS,
}
