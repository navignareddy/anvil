package raft

import (
	"math/rand/v2"
	"testing"
)

func newCore(id NodeID, hs HardState, es []Entry, u Unsafe) *Raft {
	rng := rand.New(rand.NewPCG(uint64(id), 1))
	return New(Config{ID: id, Peers: []NodeID{1, 2, 3, 4, 5}, ElectionTicks: 10, HeartbeatTicks: 2,
		Rand: rng.IntN, HardState: hs, Entries: es, Unsafe: u})
}

// drain performs all pending work and returns the messages it produced.
func drain(r *Raft) (out []Message) {
	for {
		rd, ok := r.Ready()
		if !ok {
			return out
		}
		out = append(out, rd.Early...)
		r.Persisted(rd)
		out = append(out, rd.Messages...)
	}
}

// elect makes r the leader with votes from servers 2 and 3.
func elect(t *testing.T, r *Raft) {
	t.Helper()
	for r.role != PreCandidate {
		r.Tick()
	}
	drain(r)
	for _, typ := range []MsgType{MsgPreVoteResp, MsgVoteResp} {
		term := r.hs.Term
		if typ == MsgPreVoteResp {
			term++
		}
		for _, from := range []NodeID{2, 3} {
			r.Step(Message{Type: typ, From: from, To: r.id, Term: term})
		}
		drain(r)
	}
	if r.role != Leader {
		t.Fatalf("role is %v, want leader", r.role)
	}
}

// Figure 8 of the Raft paper: an entry from an older term that sits on a
// majority can still be overwritten, so a leader must not commit it until an
// entry of its own term is on a majority too.
func TestFigure8(t *testing.T) {
	log := []Entry{{Index: 1, Term: 1}, {Index: 2, Term: 2}}
	for _, tc := range []struct {
		unsafe Unsafe
		want   uint64
	}{{Unsafe{}, 0}, {Unsafe{CommitOldTerms: true}, 2}} {
		r := newCore(1, HardState{Term: 3}, log, tc.unsafe)
		elect(t, r) // term 4; its own entry is at index 3
		for _, from := range []NodeID{2, 3} {
			r.Step(Message{Type: MsgAppResp, From: from, To: 1, Term: 4, LogIndex: 1, Match: 2})
		}
		if r.log.commit != tc.want {
			t.Errorf("unsafe=%+v: commit is %d, want %d", tc.unsafe, r.log.commit, tc.want)
		}
		for _, from := range []NodeID{2, 3} {
			r.Step(Message{Type: MsgAppResp, From: from, To: 1, Term: 4, LogIndex: 2, Match: 3})
		}
		if r.log.commit != 3 {
			t.Errorf("commit is %d after its own entry spread, want 3", r.log.commit)
		}
	}
}

func TestLeaderCountsItselfOnlyAfterFlushing(t *testing.T) {
	r := newCore(1, HardState{}, nil, Unsafe{})
	elect(t, r)
	r.Propose([]byte("x"))
	rd, _ := r.Ready() // handed to the disk, not flushed yet
	r.Step(Message{Type: MsgAppResp, From: 2, To: 1, Term: 1, Match: 2})
	r.Step(Message{Type: MsgAppResp, From: 3, To: 1, Term: 1, Match: 2})
	if r.log.commit != 1 && r.log.commit != 0 {
		t.Fatalf("committed %d with only two flushed copies", r.log.commit)
	}
	r.Persisted(rd)
	if r.log.commit != 2 {
		t.Fatalf("commit is %d, want 2", r.log.commit)
	}
}

func TestReadNeedsAFreshMajority(t *testing.T) {
	r := newCore(1, HardState{}, nil, Unsafe{})
	elect(t, r)
	for _, from := range []NodeID{2, 3} {
		r.Step(Message{Type: MsgAppResp, From: from, To: 1, Term: 1, Match: 1, Round: r.round})
	}
	drain(r)
	old := r.round
	r.Read(7)
	for _, from := range []NodeID{2, 3} { // answers to heartbeats sent before the read
		r.Step(Message{Type: MsgAppResp, From: from, To: 1, Term: 1, Match: 1, Round: old})
	}
	if len(r.readyReads) != 0 {
		t.Fatal("read was confirmed by answers older than the read")
	}
	drain(r)
	r.Step(Message{Type: MsgAppResp, From: 2, To: 1, Term: 1, Match: 1, Round: r.round})
	if len(r.readyReads) != 0 {
		t.Fatal("read was confirmed by two of five servers")
	}
	r.Step(Message{Type: MsgAppResp, From: 3, To: 1, Term: 1, Match: 1, Round: r.round})
	if len(r.readyReads) != 1 {
		t.Fatal("read was not confirmed by a majority")
	}
}

func TestOneVotePerTerm(t *testing.T) {
	r := newCore(1, HardState{}, nil, Unsafe{})
	r.Step(Message{Type: MsgVote, From: 2, To: 1, Term: 5})
	r.Step(Message{Type: MsgVote, From: 3, To: 1, Term: 5})
	ms := drain(r)
	if len(ms) != 2 || ms[0].Reject || !ms[1].Reject {
		t.Fatalf("got %+v", ms)
	}
}

func TestReturningServerDoesNotDeposeLeader(t *testing.T) {
	r := newCore(1, HardState{}, nil, Unsafe{})
	r.Step(Message{Type: MsgApp, From: 2, To: 1, Term: 3})
	drain(r)
	r.Step(Message{Type: MsgPreVote, From: 5, To: 1, Term: 9, LogIndex: 9, LogTerm: 3})
	ms := drain(r)
	if len(ms) != 1 || !ms[0].Reject || r.hs.Term != 3 {
		t.Fatalf("got %+v, term %d", ms, r.hs.Term)
	}
}

func TestIsolatedLeaderStepsDown(t *testing.T) {
	r := newCore(1, HardState{}, nil, Unsafe{})
	elect(t, r)
	for range 25 {
		r.Tick()
		drain(r)
	}
	if r.role == Leader {
		t.Fatal("a leader that hears nobody is still leading")
	}
}
