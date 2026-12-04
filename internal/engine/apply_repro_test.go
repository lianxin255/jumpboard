package engine

import (
	"net"
	"testing"

	"github.com/lianxin255/jumpboard/internal/model"
)

// This file is the reproduction of one audit finding: an apply that fails
// on one port must leave the rules that were running as they were.

// TestFailedApplyKeepsTheOldUpstream checks that an apply which fails on
// one port leaves the rules that were running as they were. The retarget
// of an earlier rule in the same spec is done in place, before the port
// that cannot be bound is reached.
func TestFailedApplyKeepsTheOldUpstream(t *testing.T) {
	a, stopA := markerServer(t, "A")
	defer stopA()
	b, stopB := markerServer(t, "B")
	defer stopB()
	p := freePort(t)
	q := freePort(t)
	rule := func(port, up int) model.Mapping {
		return model.Mapping{ID: itoa(port), Name: "tcp", Protocol: model.TCP, Enabled: true,
			ListenPort: port, UpstreamHost: "127.0.0.1", UpstreamPort: up}
	}

	e := NewLocal()
	defer e.Stop()
	if _, err := e.Apply(Spec{Mappings: []model.Mapping{rule(p, a)}}); err != nil {
		t.Fatal(err)
	}
	hold, err := net.Listen("tcp", ":"+itoa(q))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()

	if _, err := e.Apply(Spec{Mappings: []model.Mapping{rule(p, b), rule(q, a)}}); err == nil {
		t.Fatal("the second apply should have failed on the taken port")
	}
	if got := dialMarker(t, p); got != "A" {
		t.Errorf("after a failed apply port %d leads to %q, want A", p, got)
	}
}
