//go:build darwin || linux

package serial

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"
)

// terminalState is a port's termios in the words the property uses.
type terminalState struct {
	iflag, oflag, cflag, lflag uint64
	cc                         [32]uint8
	ispeed, ospeed             uint64
}

func (s terminalState) String() string {
	return fmt.Sprintf("iflag %#x oflag %#x cflag %#x lflag %#x cc %x rate in %d out %d",
		s.iflag, s.oflag, s.cflag, s.lflag, s.cc, s.ispeed, s.ospeed)
}

// terminalFlags is one setting per flag word.
type terminalFlags struct {
	iflag, oflag, cflag, lflag uint64
}

// flagBit is one setting of a flag word: its name in the headers, and
// the bit the device keeps it in.
type flagBit struct {
	name  string
	value uint64
}

// presetBits lists what a previous program may have left on a device.
type presetBits struct {
	iflag, oflag, cflag, lflag []flagBit
	charSizes                  []flagBit
	sizeMask                   uint64
}

// rateCode is a rate Open takes and the word the device holds it in.
type rateCode struct {
	rate Baud
	code uint64
}

// testPTY stands in for a device. keeper holds the slave open, so its
// settings last from one step of a sample to the next; path is what
// Open takes.
type testPTY struct {
	path           string
	master, keeper int
}

// raw is the state Open must leave behind: raw mode as termios(4)
// defines it, eight data bits, and nothing else moved.
func raw(s terminalState) terminalState {
	s.iflag &^= rawCleared.iflag
	s.oflag &^= rawCleared.oflag
	s.cflag = s.cflag&^rawCleared.cflag | eightDataBits
	s.lflag &^= rawCleared.lflag
	return s
}

// drawSettings sets or clears each listed bit on a draw of its own.
func drawSettings(q *rapid.T, field string, word *uint64, bits []flagBit) {
	for _, bit := range bits {
		if rapid.Bool().Draw(q, field+"."+bit.name) {
			*word |= bit.value
		} else {
			*word &^= bit.value
		}
	}
}

// TestPropSerialOpenIsRawAtTheRequestedRate states what Open promises
// the terminal: whatever a previous program left on the device — echo,
// line editing, CR and LF translation, parity, five or six data bits,
// another rate — a port that opened is raw, carries eight bits, and
// runs at the rate asked for. What raw mode does not name, such as
// reading enabled, hang-up on close and flow control, keeps what the
// device had.
//
// The expected state is computed here from the definition of raw mode,
// never by calling the code under test. A pseudo-terminal stands in for
// the device: its termios is real, only its wires are missing.
func TestPropSerialOpenIsRawAtTheRequestedRate(t *testing.T) {
	offered := AllRates()
	if len(rateCodes) != len(offered) {
		t.Fatalf("the picker offers %d rates, the devices know %d", len(offered), len(rateCodes))
	}
	for i, rate := range offered {
		if rateCodes[i].rate != rate {
			t.Fatalf("the picker's rate at position %d is %d, the devices' is %d", i, rate, rateCodes[i].rate)
		}
	}
	rapid.Check(t, func(q *rapid.T) {
		asked := rapid.SampledFrom(rateCodes).Draw(q, "rate")
		pty := openTestPTY(q)

		preset := termState(q, pty.keeper)
		drawSettings(q, "iflag", &preset.iflag, presettable.iflag)
		drawSettings(q, "oflag", &preset.oflag, presettable.oflag)
		drawSettings(q, "cflag", &preset.cflag, presettable.cflag)
		drawSettings(q, "lflag", &preset.lflag, presettable.lflag)
		size := rapid.SampledFrom(presettable.charSizes).Draw(q, "character size")
		preset.cflag = preset.cflag&^presettable.sizeMask | size.value
		preset.setSpeed(rapid.SampledFrom(rateCodes).Draw(q, "previous rate").code)
		if err := setTermState(pty.keeper, preset); err != nil {
			q.Fatalf("preset %s: %v", pty.path, err)
		}
		before := termState(q, pty.keeper)

		conn, err := Open(pty.path, asked.rate)
		if err != nil {
			q.Fatalf("Open(%s, %d) after %s: %v", pty.path, asked.rate, before, err)
		}
		defer conn.Close()
		after := termState(q, pty.keeper)

		want := raw(before)
		want.setSpeed(asked.code)
		if after != want {
			q.Fatalf("Open(%s, %d)\n before %s\n after  %s\n want   %s",
				pty.path, asked.rate, before, after, want)
		}
	})
}
