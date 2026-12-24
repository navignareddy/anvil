package sim

import (
	"flag"
	"testing"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/replica"
)

var seeds = flag.Int("seeds", 60, "number of random chaos runs")

func TestChaosIsLinearizable(t *testing.T) {
	for s := range *seeds {
		_, r := Run(DefaultOptions(uint64(s)+1), 12*Second)
		if !r.Passed() {
			t.Errorf("seed %d: linearizable=%v timeout=%v broken=%v", r.Seed, r.Verdict.Linearizable, r.Verdict.TimedOut, r.Broken)
			if v := r.Verdict.Violation; v != nil {
				t.Errorf("  client %d %s; allowed %q", v.Culprit.Client, check.Describe(v.Culprit), v.Allowed)
			}
		}
		if r.Confirmed < 200 {
			t.Errorf("seed %d: only %d confirmed operations; the run proves little", r.Seed, r.Confirmed)
		}
	}
}

func TestSameSeedSameRun(t *testing.T) {
	for s := uint64(1); s <= 5; s++ {
		_, a := Run(DefaultOptions(s), 6*Second)
		_, b := Run(DefaultOptions(s), 6*Second)
		if a.Fingerprint != b.Fingerprint || a.Confirmed != b.Confirmed {
			t.Fatalf("seed %d gave two different runs", s)
		}
		// Observing a run, or stepping it in small pieces, must not change it.
		o := DefaultOptions(s)
		o.Observe = true
		w := New(o)
		for i := Time(0); i <= 6*Second; i += 7 * Millisecond {
			w.AdvanceTo(i)
			w.Frame(0, 10)
		}
		plain := New(DefaultOptions(s))
		plain.AdvanceTo(w.Now())
		if w.Fingerprint() != plain.Fingerprint() {
			t.Fatalf("seed %d changed when observed", s)
		}
	}
}

// TestBrokenRulesAreCaught removes one safety rule at a time. If a run with a
// rule removed still passes everywhere, the tests above prove nothing.
func TestBrokenRulesAreCaught(t *testing.T) {
	for _, b := range Bugs {
		t.Run(b.Name, func(t *testing.T) {
			for s := uint64(1); s <= 400; s++ {
				o := DefaultOptions(s)
				b.Enable(&o.Unsafe)
				if _, r := Run(o, 12*Second); !r.Passed() && !r.Verdict.TimedOut {
					t.Logf("caught at seed %d: linearizable=%v broken=%v", s, r.Verdict.Linearizable, r.Broken)
					return
				}
			}
			t.Error("not caught")
		})
	}
}

func TestBugsAreDistinct(t *testing.T) {
	seen := map[replica.Unsafe]string{}
	for _, b := range Bugs {
		var u replica.Unsafe
		b.Enable(&u)
		if other, dup := seen[u]; dup || u == (replica.Unsafe{}) {
			t.Errorf("%s does nothing new (%s)", b.Name, other)
		}
		seen[u] = b.Name
	}
}
