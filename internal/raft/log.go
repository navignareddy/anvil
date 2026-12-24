package raft

// raftLog holds the entries after a base position. Entries up to stable are on
// disk; entries up to applied have been handed to the state machine.
type raftLog struct {
	baseIndex, baseTerm uint64
	entries             []Entry
	stable              uint64
	commit              uint64
	applied             uint64
}

func (l *raftLog) lastIndex() uint64 { return l.baseIndex + uint64(len(l.entries)) }

func (l *raftLog) lastTerm() uint64 {
	if len(l.entries) == 0 {
		return l.baseTerm
	}
	return l.entries[len(l.entries)-1].Term
}

// term returns the term at index i, or false if i was compacted or is beyond
// the end of the log.
func (l *raftLog) term(i uint64) (uint64, bool) {
	switch {
	case i == l.baseIndex:
		return l.baseTerm, true
	case i < l.baseIndex || i > l.lastIndex():
		return 0, false
	}
	return l.entries[i-l.baseIndex-1].Term, true
}

// slice returns entries in [lo, hi].
func (l *raftLog) slice(lo, hi uint64) []Entry {
	if lo > hi {
		return nil
	}
	return l.entries[lo-l.baseIndex-1 : hi-l.baseIndex : hi-l.baseIndex]
}

func (l *raftLog) append(es ...Entry) { l.entries = append(l.entries, es...) }

// truncateFrom drops entries at i and after.
func (l *raftLog) truncateFrom(i uint64) {
	assertf(i > l.commit, "truncating committed entry %d (commit %d)", i, l.commit)
	// Copy so that slices already handed out in messages are never overwritten.
	l.entries = append([]Entry(nil), l.entries[:i-l.baseIndex-1]...)
	l.stable = min(l.stable, i-1)
}

// compact forgets entries up to and including i.
func (l *raftLog) compact(i uint64) {
	if i <= l.baseIndex {
		return
	}
	t, ok := l.term(i)
	assertf(ok && i <= l.applied, "compacting unapplied entry %d (applied %d)", i, l.applied)
	l.entries = append([]Entry(nil), l.entries[i-l.baseIndex:]...)
	l.baseIndex, l.baseTerm = i, t
}

// atLeastAsUpToDate is the voting rule of section 5.4.1.
func (l *raftLog) atLeastAsUpToDate(index, term uint64) bool {
	return term > l.lastTerm() || (term == l.lastTerm() && index >= l.lastIndex())
}
