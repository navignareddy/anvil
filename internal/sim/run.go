package sim

import (
	"time"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/kv"
)

// Report is the outcome of one full chaos run.
type Report struct {
	Seed        uint64
	Verdict     check.Verdict
	Broken      []string // internal invariants that failed
	Confirmed   int
	Unknown     int
	Fingerprint uint64
	Stats       Stats
}

// Passed reports whether the run was fully correct.
func (r Report) Passed() bool { return r.Verdict.Linearizable && len(r.Broken) == 0 }

// Run executes a chaos run: faults for d, then a calm period in which the
// cluster must recover, answer every client and agree on one state.
func Run(o Options, d Time) (*World, Report) {
	w := New(o)
	w.AdvanceTo(d)
	w.StopChaos()
	w.AdvanceTo(d + 2*Second)
	w.StopClients()
	// Read every key once more, so that a write lost near the end is noticed.
	for k := 1; k <= o.Keys; k++ {
		w.Do(kv.Command{Op: kv.Get, Key: keyName(k)})
	}
	w.AdvanceTo(d + 7*Second)
	w.checkSettled()

	r := Report{Seed: o.Seed, Broken: w.Violations, Fingerprint: w.trace, Stats: w.Stats}
	r.Confirmed, r.Unknown = check.Counts(w.history)
	limit := 5 * time.Second
	if len(r.Broken) > 0 {
		limit = 100 * time.Millisecond // already failed; only look for an easy explanation
	}
	r.Verdict = check.History(w.history, limit)
	return w, r
}

// checkSettled requires progress and agreement once faults have stopped.
func (w *World) checkSettled() {
	if w.Leader() == 0 {
		w.violate("no leader five seconds after all faults ended")
		return
	}
	for _, o := range w.history {
		if o.Outcome == check.Pending {
			w.violate("client %d never got an answer", o.Client)
			break
		}
	}
	var want uint64
	for i, n := range w.nodes {
		if n.rep == nil {
			w.violate("N%d is not running", n.id)
			continue
		}
		h := n.rep.Store().Hash()
		if i == 0 {
			want = h
		} else if h != want {
			w.violate("N%d holds different data from N1", n.id)
		}
	}
}
