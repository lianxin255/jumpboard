package app

import (
	"reflect"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/serial"
)

// TestPropHangUpOnlyClearsTerminal: hangUp drops the terminal and touches
// nothing else on the session, whatever state it is in. 951d696: clearing
// `starting` here made the next frame spawn another shell, one per frame.
func TestPropHangUpOnlyClearsTerminal(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		text := func(label string) string { return rapid.StringN(0, 24, 64).Draw(t, label) }
		s := &tabSession{
			id:             rapid.IntRange(1, 50).Draw(t, "id"),
			kind:           termKind(rapid.IntRange(0, 2).Draw(t, "kind")),
			name:           text("name"),
			termLn:         text("termLn"),
			starting:       rapid.Bool().Draw(t, "starting"),
			err:            text("err"),
			done:           rapid.Bool().Draw(t, "done"),
			probePick:      text("probePick"),
			serialPick:     text("serialPick"),
			serialRatePick: rapid.SampledFrom(serialRateNames).Draw(t, "serialRatePick"),
			serialLoaded:   rapid.Bool().Draw(t, "serialLoaded"),
			serialLoad:     rapid.Bool().Draw(t, "serialLoad"),
			serialPorts: rapid.SliceOfN(rapid.Custom(func(t *rapid.T) serial.Port {
				return serial.Port{Name: text("portName"), Hint: text("portHint")}
			}), 0, 3).Draw(t, "serialPorts"),
		}
		// term stays nil: a live terminal needs a PTY, and the point here is
		// what hangUp must leave alone.
		want := *s
		want.serialPorts = slices.Clone(s.serialPorts)

		v := &View{}
		v.hangUp(s)

		if !reflect.DeepEqual(s, &want) {
			t.Fatalf("hangUp changed session: before=%+v after=%+v", want, *s)
		}
	})
}
