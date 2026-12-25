package session

import (
	"reflect"
	"testing"

	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/sim"
)

func run(t *testing.T, s *Session, until sim.Time, acts ...Action) {
	t.Helper()
	for _, a := range acts {
		if err := s.Act(a); err != nil {
			t.Fatal(err)
		}
	}
	s.Frame(until, 0, 12)
}

func TestReplayAndRewind(t *testing.T) {
	s, err := New(Setup{Seed: 5})
	if err != nil {
		t.Fatal(err)
	}
	run(t, s, sim.Second)
	run(t, s, 2*sim.Second, Action{Do: "put", Key: "cart:sam", Value: "shoes"}, Action{Do: "kill", Node: s.world.Leader()})
	run(t, s, 4*sim.Second, Action{Do: "isolate", Group: []raft.NodeID{1, 2}}, Action{Do: "get", Key: "cart:sam"})
	want := s.Frame(4*sim.Second, 0, 12)

	copied, err := Load(s.Recording())
	if err != nil {
		t.Fatal(err)
	}
	if got := copied.Frame(4*sim.Second, 0, 12); !reflect.DeepEqual(got, want) {
		t.Fatal("a replay differs from the original")
	}
	back, err := s.Rewind(3 * sim.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Frame(4*sim.Second, 0, 12); !reflect.DeepEqual(got, want) {
		t.Fatal("rewinding and running forward again gave a different result")
	}
}

// The challenge in the console: confirmed carts survive a blackout, unless the
// visitor has switched disk flushes off.
func TestBlackoutChallenge(t *testing.T) {
	for _, rule := range []string{"", "skip-flush"} {
		lost := 0
		for seed := uint64(1); seed <= 20; seed++ {
			s, _ := New(Setup{Seed: seed, Break: rule})
			run(t, s, sim.Second)
			run(t, s, 2*sim.Second, Action{Do: "put", Key: "cart:sam", Value: "shoes"})
			if f := s.Frame(2*sim.Second, 0, 1); f.User[0].State != "ok" {
				t.Fatalf("seed %d: the write was not confirmed", seed)
			}
			run(t, s, 2200*sim.Millisecond, Action{Do: "blackout"})
			run(t, s, 5*sim.Second, Action{Do: "restore"})
			run(t, s, 7*sim.Second, Action{Do: "get", Key: "cart:sam"})
			if !s.Check().Linearizable {
				lost++
			}
		}
		if rule == "" && lost > 0 {
			t.Errorf("%d of 20 blackouts lost a confirmed cart", lost)
		}
		if rule != "" && lost < 10 {
			t.Errorf("without flushes only %d of 20 blackouts were noticed", lost)
		}
		t.Logf("rule removed: %q, runs that broke a promise: %d of 20", rule, lost)
	}
}
