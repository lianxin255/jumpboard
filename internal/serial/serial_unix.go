//go:build darwin || linux

package serial

import (
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// List returns the system's dial-out ports in stable name order.
func List() []Port {
	ps := []Port{}
	for _, pattern := range devicePatterns {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			ps = append(ps, Port{Name: path, Hint: filepath.Base(path)})
		}
	}
	return normalize(ps)
}

func open(path string, rate int) (io.ReadWriteCloser, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|extraOpenFlags, 0)
	if err != nil {
		return nil, openErr(path, err)
	}
	// The descriptor is opened non-blocking so an absent device fails at
	// once; the file it becomes must block, or a read returns immediately
	// with nothing and the terminal spins.
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, openErr(path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if f == nil {
		unix.Close(fd)
		return nil, openErr(path, os.ErrInvalid)
	}
	if err := setRaw(fd, rate); err != nil {
		f.Close()
		return nil, openErr(path, err)
	}
	return f, nil
}

func setRaw(fd, rate int) error {
	t, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return err
	}
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
		unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8
	setSpeed(t, rate)
	return unix.IoctlSetTermios(fd, setTermios, t)
}
