//go:build linux

package serial

import (
	"strconv"

	"pgregory.net/rapid"

	"golang.org/x/sys/unix"
)

// rawCleared is what raw mode turns off, by the definition of
// cfmakeraw(3); eightDataBits is the character size it leaves.
var (
	rawCleared = terminalFlags{
		iflag: unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP |
			unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON,
		oflag: unix.OPOST,
		cflag: unix.CSIZE | unix.PARENB,
		lflag: unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN,
	}
	eightDataBits = uint64(unix.CS8)
)

// rateCodes: a Linux device is told its rate as a B code in cflag.
var rateCodes = []rateCode{
	{Baud9600, unix.B9600}, {Baud19200, unix.B19200}, {Baud38400, unix.B38400},
	{Baud57600, unix.B57600}, {Baud115200, unix.B115200}, {Baud230400, unix.B230400},
}

// presettable leaves out what the driver owns: the rate bits, drawn on
// their own; EXTPROC, which hands the line to the far end; and FLUSHO
// and PENDIN, which a Linux pseudo-terminal stores like any other
// setting but Darwin's driver moves, so they are left out on both for
// the same names. It also leaves out the character size, parity and
// CREAD: a Linux pseudo-terminal answers every write with eight data
// bits, no parity and reading enabled, so a device that carries
// anything else cannot be reached here. Those three are reached on
// Darwin, against the same code.
var presettable = presetBits{
	iflag: []flagBit{
		{"IGNBRK", unix.IGNBRK}, {"BRKINT", unix.BRKINT}, {"PARMRK", unix.PARMRK},
		{"ISTRIP", unix.ISTRIP}, {"INLCR", unix.INLCR}, {"IGNCR", unix.IGNCR},
		{"ICRNL", unix.ICRNL}, {"IXON", unix.IXON}, {"IXOFF", unix.IXOFF},
		{"IXANY", unix.IXANY}, {"IMAXBEL", unix.IMAXBEL}, {"IUTF8", unix.IUTF8},
	},
	oflag: []flagBit{
		{"OPOST", unix.OPOST}, {"ONLCR", unix.ONLCR}, {"OCRNL", unix.OCRNL},
		{"ONOCR", unix.ONOCR}, {"ONLRET", unix.ONLRET}, {"OFILL", unix.OFILL},
		{"OFDEL", unix.OFDEL},
	},
	cflag: []flagBit{
		{"CSTOPB", unix.CSTOPB}, {"PARODD", unix.PARODD}, {"HUPCL", unix.HUPCL},
		{"CLOCAL", unix.CLOCAL},
		{"CRTSCTS", unix.CRTSCTS}, {"CMSPAR", unix.CMSPAR},
	},
	lflag: []flagBit{
		{"ISIG", unix.ISIG}, {"ICANON", unix.ICANON}, {"ECHO", unix.ECHO},
		{"ECHOE", unix.ECHOE}, {"ECHOK", unix.ECHOK}, {"ECHONL", unix.ECHONL},
		{"ECHOPRT", unix.ECHOPRT}, {"ECHOCTL", unix.ECHOCTL}, {"IEXTEN", unix.IEXTEN},
		{"TOSTOP", unix.TOSTOP}, {"NOFLSH", unix.NOFLSH},
	},
	charSizes: []flagBit{{"CS8", unix.CS8}},
	sizeMask:  unix.CSIZE,
}

func (s *terminalState) setSpeed(code uint64) {
	s.cflag = s.cflag&^unix.CBAUD | code
	s.ispeed, s.ospeed = code, code
}

func openTestPTY(tb *rapid.T) testPTY {
	tb.Helper()
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		tb.Fatalf("open /dev/ptmx: %v", err)
	}
	tb.Cleanup(func() { unix.Close(master) })
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		tb.Fatalf("unlock the slave of /dev/ptmx: %v", err)
	}
	number, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		tb.Fatalf("name the slave of /dev/ptmx: %v", err)
	}
	path := "/dev/pts/" + strconv.Itoa(number)
	keeper, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		tb.Fatalf("open %s: %v", path, err)
	}
	tb.Cleanup(func() { unix.Close(keeper) })
	return testPTY{path: path, master: master, keeper: keeper}
}

func termState(tb *rapid.T, fd int) terminalState {
	tb.Helper()
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		tb.Fatalf("read the port's settings: %v", err)
	}
	s := terminalState{
		iflag: uint64(t.Iflag), oflag: uint64(t.Oflag),
		cflag: uint64(t.Cflag), lflag: uint64(t.Lflag),
		ispeed: uint64(t.Cflag & unix.CBAUD),
	}
	s.ospeed = s.ispeed
	copy(s.cc[:], t.Cc[:])
	return s
}

func setTermState(fd int, s terminalState) error {
	t := unix.Termios{
		Iflag: uint32(s.iflag), Oflag: uint32(s.oflag),
		Cflag: uint32(s.cflag), Lflag: uint32(s.lflag),
	}
	copy(t.Cc[:], s.cc[:])
	return unix.IoctlSetTermios(fd, unix.TCSETS, &t)
}
