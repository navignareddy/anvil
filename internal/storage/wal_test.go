package storage

import (
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/navignareddy/anvil/internal/raft"
)

// TestPowerLoss runs random writes against a disk that loses power at random
// flushes. Everything Save confirmed must survive, and what is recovered may
// include at most a prefix of the write that was interrupted.
func TestPowerLoss(t *testing.T) {
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 1))
		fs := NewMemFS()
		w, st, err := Open(fs, Options{})
		if err != nil {
			t.Fatal(err)
		}
		last := func() uint64 { return st.Snapshot.Index + uint64(len(st.Entries)) }
		for step := range 60 {
			if rng.IntN(8) == 0 {
				fs.SyncsUntilPowerLoss = 1 + rng.IntN(3)
			}
			next := State{HardState: st.HardState, Snapshot: st.Snapshot, Entries: append([]raft.Entry(nil), st.Entries...)}
			if rng.IntN(6) == 0 && len(st.Entries) > 0 {
				k := rng.IntN(len(st.Entries))
				e := st.Entries[k]
				next.Snapshot = raft.Snapshot{Index: e.Index, Term: e.Term, Data: []byte{byte(step)}}
				next.Entries = next.Entries[k+1:]
				err = w.SaveSnapshot(next.Snapshot, next.Entries)
			} else {
				from := last() + 1 - uint64(rng.IntN(len(st.Entries)+1)) // may overwrite a suffix
				next.HardState.Term++
				next.Entries = next.Entries[:from-st.Snapshot.Index-1]
				var add []raft.Entry
				for i := range 1 + rng.IntN(4) {
					add = append(add, raft.Entry{Index: from + uint64(i), Term: next.HardState.Term, Data: make([]byte, 1+rng.IntN(40))})
				}
				next.Entries = append(next.Entries, add...)
				err = w.Save(&next.HardState, add)
			}
			if err == nil {
				st = next
				if rng.IntN(10) != 0 {
					continue
				}
			}
			interrupted := err != nil
			fs.PowerLoss(rng.IntN)
			fs.PowerOn()
			var got State
			if w, got, err = Open(fs, Options{}); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if !interrupted && !same(got, st) {
				t.Fatalf("seed %d step %d: confirmed state lost\n got %+v\nwant %+v", seed, step, got, st)
			}
			if interrupted && !same(got, st) && !between(got, st, next) {
				t.Fatalf("seed %d step %d: impossible state\n got %+v\n old %+v\n new %+v", seed, step, got, st, next)
			}
			st = got
		}
	}
}

func same(a, b State) bool {
	return a.HardState == b.HardState && a.Snapshot.Index == b.Snapshot.Index &&
		len(a.Entries) == len(b.Entries) && (len(a.Entries) == 0 || reflect.DeepEqual(a.Entries, b.Entries))
}

// between accepts a torn write: the new term with a prefix of the new entries,
// or the new snapshot with the old log.
func between(got, old, next State) bool {
	if got.Snapshot.Index != next.Snapshot.Index {
		return false
	}
	if got.HardState != next.HardState && got.HardState != old.HardState {
		return false
	}
	for i, e := range got.Entries {
		inNew := i < len(next.Entries) && reflect.DeepEqual(e, next.Entries[i])
		inOld := i < len(old.Entries) && reflect.DeepEqual(e, old.Entries[i])
		if !inNew && !inOld {
			return false
		}
	}
	return true
}

func TestDirFS(t *testing.T) {
	fs, err := NewDirFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, _, err := Open(fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	es := []raft.Entry{{Index: 1, Term: 1, Data: []byte("a")}, {Index: 2, Term: 1, Data: []byte("b")}, {Index: 3, Term: 2}}
	if err := w.Save(&raft.HardState{Term: 2, Vote: 3}, es); err != nil {
		t.Fatal(err)
	}
	if err := w.SaveSnapshot(raft.Snapshot{Index: 2, Term: 1, Data: []byte("s")}, es[2:]); err != nil {
		t.Fatal(err)
	}
	w.Close()
	_, st, err := Open(fs, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if st.HardState != (raft.HardState{Term: 2, Vote: 3}) || st.Snapshot.Index != 2 || len(st.Entries) != 1 || st.Entries[0].Index != 3 {
		t.Fatalf("recovered %+v", st)
	}
	names, _ := fs.List()
	if len(names) != 2 {
		t.Fatalf("old files were not removed: %v", names)
	}
}
