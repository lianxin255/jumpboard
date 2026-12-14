//go:build darwin

package serial

import (
	"bytes"

	"pgregory.net/rapid"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A pseudo-terminal master of Darwin names, grants and unlocks its
// slave with three requests on /dev/ptmx. x/sys spells only the first;
// the others are TIOCPTYGRANT and TIOCPTYUNLK of <sys/ttycom.h>.
const (
	ptyGrant = 0x20007454
	ptyUnlk  = 0x20007452

	// The flow-control bits of cflag, from <sys/termios.h>; x/sys does
	// not spell them.
	ctsFlowOfOutput = 0x00010000 // CCTS_OFLOW
	rtsFlowOfInput  = 0x00020000 // CRTS_IFLOW
	dtrFlowOfInput  = 0x00040000 // CDTR_IFLOW
	dsrFlowOfOutput = 0x00080000 // CDSR_OFLOW
	dcdFlowOfOutput = 0x00100000 // CCAR_OFLOW
)

// rawCleared is what raw mode turns off — the settings cfmakeraw(3)
// clears by the definition Linux's C library gives it — and eightDataBits
// is the character size it leaves. Darwin's own cfmakeraw(3) does more,
// and Open keeps this definition: it leaves what the device had of IXOFF
// (input software flow control), CREAD (the receiver), IGNBRK, IXANY and
// IMAXBEL, and of ECHOE, ECHOK, TOSTOP, NOFLSH and PENDIN. Of those,
// a device that came with IXOFF on or CREAD off stays that way.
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

// rateCodes: a Darwin device is told its rate as the number itself.
var rateCodes = []rateCode{
	{Baud9600, 9600}, {Baud19200, 19200}, {Baud38400, 38400},
	{Baud57600, 57600}, {Baud115200, 115200}, {Baud230400, 230400},
}

// presettable leaves out what the driver owns: CIGNORE, which makes it
// drop the rest of cflag; EXTPROC, which it discards; and FLUSHO and
// PENDIN, status bits it moves on its own — input from the far end
// clears FLUSHO, and PENDIN, once set, is not cleared by a write that
// leaves it out. The character size and the rate are drawn on their own.
var presettable = presetBits{
	iflag: []flagBit{
		{"IGNBRK", unix.IGNBRK}, {"BRKINT", unix.BRKINT}, {"PARMRK", unix.PARMRK},
		{"ISTRIP", unix.ISTRIP}, {"INLCR", unix.INLCR}, {"IGNCR", unix.IGNCR},
		{"ICRNL", unix.ICRNL}, {"IXON", unix.IXON}, {"IXOFF", unix.IXOFF},
		{"IXANY", unix.IXANY}, {"IMAXBEL", unix.IMAXBEL}, {"IUTF8", unix.IUTF8},
	},
	oflag: []flagBit{
		{"OPOST", unix.OPOST}, {"ONLCR", unix.ONLCR}, {"OXTABS", unix.OXTABS},
		{"ONOEOT", unix.ONOEOT}, {"OCRNL", unix.OCRNL}, {"ONOCR", unix.ONOCR},
		{"ONLRET", unix.ONLRET}, {"OFILL", unix.OFILL}, {"OFDEL", unix.OFDEL},
	},
	cflag: []flagBit{
		{"CSTOPB", unix.CSTOPB}, {"CREAD", unix.CREAD}, {"PARENB", unix.PARENB},
		{"PARODD", unix.PARODD}, {"HUPCL", unix.HUPCL}, {"CLOCAL", unix.CLOCAL},
		{"CCTS_OFLOW", ctsFlowOfOutput}, {"CRTS_IFLOW", rtsFlowOfInput},
		{"CDTR_IFLOW", dtrFlowOfInput}, {"CDSR_OFLOW", dsrFlowOfOutput},
		{"CCAR_OFLOW", dcdFlowOfOutput},
	},
	lflag: []flagBit{
		{"ECHOKE", unix.ECHOKE}, {"ECHOE", unix.ECHOE}, {"ECHOK", unix.ECHOK},
		{"ECHO", unix.ECHO}, {"ECHONL", unix.ECHONL}, {"ECHOPRT", unix.ECHOPRT},
		{"ECHOCTL", unix.ECHOCTL}, {"ISIG", unix.ISIG}, {"ICANON", unix.ICANON},
		{"IEXTEN", unix.IEXTEN}, {"TOSTOP", unix.TOSTOP}, {"NOFLSH", unix.NOFLSH},
	},
	charSizes: []flagBit{
		{"CS5", unix.CS5}, {"CS6", unix.CS6}, {"CS7", unix.CS7}, {"CS8", unix.CS8},
	},
	sizeMask: unix.CSIZE,
}

func (s *terminalState) setSpeed(code uint64) {
	s.ispeed, s.ospeed = code, code
}

func openTestPTY(tb *rapid.T) testPTY {
	tb.Helper()
	master, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		tb.Fatalf("open /dev/ptmx: %v", err)
	}
	tb.Cleanup(func() { unix.Close(master) })
	var name [128]byte
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(master),
		uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0])))
	if errno != 0 {
		tb.Fatalf("name the slave of /dev/ptmx: %v", errno)
	}
	path := string(name[:bytes.IndexByte(name[:], 0)])
	for _, request := range []struct {
		what string
		code uintptr
	}{{"grant", ptyGrant}, {"unlock", ptyUnlk}} {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(master), request.code, 0); errno != 0 {
			tb.Fatalf("%s %s: %v", request.what, path, errno)
		}
	}
	keeper, err := unix.Open(path, unix.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		tb.Fatalf("open %s: %v", path, err)
	}
	tb.Cleanup(func() { unix.Close(keeper) })
	return testPTY{path: path, master: master, keeper: keeper}
}

func termState(tb *rapid.T, fd int) terminalState {
	tb.Helper()
	t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		tb.Fatalf("read the port's settings: %v", err)
	}
	s := terminalState{
		iflag: t.Iflag, oflag: t.Oflag, cflag: t.Cflag, lflag: t.Lflag,
		ispeed: t.Ispeed, ospeed: t.Ospeed,
	}
	copy(s.cc[:], t.Cc[:])
	return s
}

func setTermState(fd int, s terminalState) error {
	t := unix.Termios{
		Iflag: s.iflag, Oflag: s.oflag, Cflag: s.cflag, Lflag: s.lflag,
		Ispeed: s.ispeed, Ospeed: s.ospeed,
	}
	copy(t.Cc[:], s.cc[:])
	return unix.IoctlSetTermios(fd, unix.TIOCSETA, &t)
}
