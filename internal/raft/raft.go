package raft

import "slices"

type progressState uint8

const (
	probing     progressState = iota // looking for the point where logs agree
	replicating                      // streaming entries without waiting
	snapshotting
)

// progress is what a leader knows about one follower.
type progress struct {
	match, next uint64
	state       progressState
	probeSent   bool
	snapIndex   uint64
	snapTicks   int
	round       uint64 // highest ReadIndex round this follower echoed
	active      bool   // heard from since the last quorum check
}

type pendingRead struct {
	id, index, round uint64
}

// Raft is one server's consensus state. It is not safe for concurrent use.
type Raft struct {
	cfg    Config
	id     NodeID
	peers  []NodeID // everyone but id, sorted
	quorum int

	role   Role
	hs     HardState
	saved  HardState
	leader NodeID
	log    raftLog
	snap   Snapshot // latest snapshot, sent to followers that are far behind

	incoming *Snapshot // received from the leader, not yet saved

	votes    map[NodeID]bool
	progress map[NodeID]*progress

	elapsed        int
	timeout        int
	sinceHeartbeat int

	round         uint64
	reads         []pendingRead // confirmed in order
	waitingReads  []uint64      // waiting for the first commit of this term
	needBroadcast bool

	early, late  []Message
	readyReads   []ReadState
	droppedReads []uint64
}

// New restores a server from its durable state. It always starts as a follower.
func New(cfg Config) *Raft {
	assertf(cfg.ID != None && slices.Contains(cfg.Peers, cfg.ID), "peers must include id %d", cfg.ID)
	assertf(cfg.HeartbeatTicks > 0 && cfg.ElectionTicks > cfg.HeartbeatTicks, "election timeout must exceed heartbeat")
	r := &Raft{
		cfg: cfg, id: cfg.ID, quorum: len(cfg.Peers)/2 + 1,
		hs: cfg.HardState, saved: cfg.HardState, snap: cfg.Snapshot,
	}
	for _, p := range cfg.Peers {
		if p != cfg.ID {
			r.peers = append(r.peers, p)
		}
	}
	slices.Sort(r.peers)
	s := cfg.Snapshot
	r.log = raftLog{baseIndex: s.Index, baseTerm: s.Term, commit: s.Index, applied: s.Index}
	for i, e := range cfg.Entries {
		assertf(e.Index == s.Index+1+uint64(i), "restored log has a gap at %d", e.Index)
	}
	r.log.append(cfg.Entries...)
	r.log.stable = r.log.lastIndex()
	r.resetTimer()
	return r
}

// Status is a read-only view for dashboards and tests.
type Status struct {
	ID        NodeID
	Role      Role
	Term      uint64
	Vote      NodeID
	Leader    NodeID
	Commit    uint64
	Applied   uint64
	LastIndex uint64
	BaseIndex uint64
	SnapIndex uint64
	Votes     int
	Match     map[NodeID]uint64 // leaders only
}

// Status returns the current view.
func (r *Raft) Status() Status {
	s := Status{
		ID: r.id, Role: r.role, Term: r.hs.Term, Vote: r.hs.Vote, Leader: r.leader,
		Commit: r.log.commit, Applied: r.log.applied, LastIndex: r.log.lastIndex(),
		BaseIndex: r.log.baseIndex, SnapIndex: r.snap.Index,
	}
	for _, ok := range r.votes {
		if ok {
			s.Votes++
		}
	}
	if r.role == Leader {
		s.Match = map[NodeID]uint64{r.id: r.log.stable}
		for id, p := range r.progress {
			s.Match[id] = p.match
		}
	}
	return s
}

// Tail returns up to n of the newest entries, for display.
func (r *Raft) Tail(n int) []Entry {
	last := r.log.lastIndex()
	lo := r.log.baseIndex + 1
	if last >= uint64(n) {
		lo = max(lo, last-uint64(n)+1)
	}
	return r.log.slice(lo, last)
}

func (r *Raft) trace(kind EventKind, peer NodeID, index uint64) {
	if r.cfg.Trace != nil {
		r.cfg.Trace(Event{Kind: kind, Node: r.id, Term: r.hs.Term, Peer: peer, Index: index})
	}
}

func (r *Raft) resetTimer() {
	r.elapsed = 0
	r.timeout = r.cfg.ElectionTicks + r.cfg.Rand(r.cfg.ElectionTicks)
}

// ---- inputs ----

// Tick advances logical time by one step.
func (r *Raft) Tick() {
	r.elapsed++
	if r.role != Leader {
		if r.elapsed >= r.timeout {
			r.campaign(true)
		}
		return
	}
	if r.elapsed >= r.cfg.ElectionTicks {
		r.elapsed = 0
		// A leader that cannot hear a majority steps down, so clients stuck
		// on the small side of a partition find out quickly.
		alive := 1
		for _, p := range r.progress {
			if p.active {
				alive++
			}
			p.active = false
		}
		if alive < r.quorum {
			r.becomeFollower(r.hs.Term, None)
			return
		}
	}
	for _, id := range r.peers {
		if p := r.progress[id]; p.state == snapshotting {
			if p.snapTicks++; p.snapTicks >= 2*r.cfg.ElectionTicks {
				p.state, p.probeSent = probing, false // assume it was lost
			}
		}
	}
	r.sinceHeartbeat++
	if r.sinceHeartbeat >= r.cfg.HeartbeatTicks {
		r.needBroadcast = true
	}
}

// Propose appends data to the log if this server leads. The entry is only
// final once it comes back in Ready.Committed with the same index and term.
func (r *Raft) Propose(data []byte) (index, term uint64, ok bool) {
	if r.role != Leader {
		return 0, 0, false
	}
	e := Entry{Index: r.log.lastIndex() + 1, Term: r.hs.Term, Data: data}
	r.log.append(e)
	return e.Index, e.Term, true
}

// Read asks for permission to serve a linearizable read (section 6.4 of the
// thesis). The answer arrives in Ready.Reads or Ready.DroppedReads.
func (r *Raft) Read(id uint64) bool {
	if r.role != Leader {
		return false
	}
	if r.cfg.Unsafe.SkipReadIndex {
		r.readyReads = append(r.readyReads, ReadState{ID: id, Index: r.log.applied})
		return true
	}
	// Until something from this term commits, the leader cannot know how far
	// the previous leader got.
	if t, _ := r.log.term(r.log.commit); t != r.hs.Term {
		r.waitingReads = append(r.waitingReads, id)
		return true
	}
	r.queueRead(id)
	return true
}

func (r *Raft) queueRead(id uint64) {
	if r.quorum == 1 {
		r.readyReads = append(r.readyReads, ReadState{ID: id, Index: r.log.commit})
		return
	}
	// The next broadcast, not one already in flight, must be answered.
	r.reads = append(r.reads, pendingRead{id: id, index: r.log.commit, round: r.round + 1})
	r.needBroadcast = true
}

// Step handles a message from another server.
func (r *Raft) Step(m Message) {
	if m.To != r.id || !slices.Contains(r.peers, m.From) {
		return
	}
	// Pre-votes ask "would you vote for me?" and never change anyone's term.
	switch {
	case m.Type == MsgPreVote:
		r.handlePreVote(m)
		return
	case m.Type == MsgPreVoteResp && !m.Reject:
		if r.role == PreCandidate && m.Term == r.hs.Term+1 {
			r.votes[m.From] = true
			if r.countVotes() >= r.quorum {
				r.campaign(false)
			}
		}
		return
	}

	if m.Term > r.hs.Term {
		leader := None
		if m.Type == MsgApp || m.Type == MsgSnap {
			leader = m.From
		}
		r.becomeFollower(m.Term, leader)
	} else if m.Term < r.hs.Term {
		switch m.Type {
		case MsgApp, MsgSnap:
			r.sendLate(Message{Type: MsgAppResp, To: m.From, Reject: true}) // tells a stale leader to step down
		case MsgVote:
			r.sendLate(Message{Type: MsgVoteResp, To: m.From, Reject: true})
		}
		return
	}

	switch m.Type {
	case MsgVote:
		r.handleVote(m)
	case MsgVoteResp:
		if r.role == Candidate {
			r.votes[m.From] = !m.Reject
			if r.countVotes() >= r.quorum {
				r.becomeLeader()
			}
		}
	case MsgApp:
		r.followLeader(m.From)
		r.handleAppend(m)
	case MsgSnap:
		r.followLeader(m.From)
		r.handleSnapshot(m)
	case MsgAppResp:
		if r.role == Leader {
			r.handleAppendResp(m)
		}
	}
}

// ---- elections ----

func (r *Raft) countVotes() (n int) {
	for _, ok := range r.votes {
		if ok {
			n++
		}
	}
	return n
}

func (r *Raft) becomeFollower(term uint64, leader NodeID) {
	wasLeader := r.role == Leader
	if term > r.hs.Term {
		r.hs = HardState{Term: term}
	}
	r.role, r.leader = Follower, leader
	r.votes, r.progress = nil, nil
	r.resetTimer()
	for _, rd := range r.reads {
		r.droppedReads = append(r.droppedReads, rd.id)
	}
	r.droppedReads = append(r.droppedReads, r.waitingReads...)
	r.reads, r.waitingReads, r.needBroadcast = nil, nil, false
	if wasLeader {
		r.trace(EvSteppedDown, leader, 0)
	}
}

func (r *Raft) followLeader(id NodeID) {
	assertf(r.role != Leader, "two leaders in term %d: %d and %d", r.hs.Term, r.id, id)
	if r.role != Follower {
		r.becomeFollower(r.hs.Term, id)
	}
	r.leader = id
	r.elapsed = 0
}

func (r *Raft) campaign(pre bool) {
	r.leader = None
	r.votes = map[NodeID]bool{r.id: true}
	r.resetTimer()
	typ, term := MsgVote, r.hs.Term+1
	if pre {
		r.role, typ = PreCandidate, MsgPreVote
	} else {
		r.role = Candidate
		r.hs = HardState{Term: term, Vote: r.id}
		r.trace(EvElectionStarted, None, 0)
	}
	if r.quorum == 1 {
		if pre {
			r.campaign(false)
		} else {
			r.becomeLeader()
		}
		return
	}
	for _, p := range r.peers {
		m := Message{Type: typ, To: p, LogIndex: r.log.lastIndex(), LogTerm: r.log.lastTerm()}
		r.sendLate(m)
		r.late[len(r.late)-1].Term = term
	}
}

func (r *Raft) logOK(m Message) bool {
	return r.cfg.Unsafe.SkipVoteLogCheck || r.log.atLeastAsUpToDate(m.LogIndex, m.LogTerm)
}

func (r *Raft) handlePreVote(m Message) {
	// Refuse while a leader is alive: a server coming back from a partition
	// must not depose a healthy leader.
	leaderAlive := r.role == Leader || (r.leader != None && r.elapsed < r.cfg.ElectionTicks)
	if m.Term > r.hs.Term && !leaderAlive && r.logOK(m) {
		r.sendLate(Message{Type: MsgPreVoteResp, To: m.From})
		r.late[len(r.late)-1].Term = m.Term
		return
	}
	r.sendLate(Message{Type: MsgPreVoteResp, To: m.From, Reject: true})
}

func (r *Raft) handleVote(m Message) {
	free := r.hs.Vote == m.From || (r.hs.Vote == None && r.leader == None)
	if free && r.logOK(m) {
		if r.hs.Vote == None {
			r.trace(EvVoteGranted, m.From, 0)
		}
		r.hs.Vote = m.From
		r.elapsed = 0
		r.sendLate(Message{Type: MsgVoteResp, To: m.From})
		return
	}
	r.sendLate(Message{Type: MsgVoteResp, To: m.From, Reject: true})
}

func (r *Raft) becomeLeader() {
	r.role, r.leader, r.votes = Leader, r.id, nil
	r.elapsed, r.sinceHeartbeat = 0, 0
	r.round = 0
	r.progress = make(map[NodeID]*progress, len(r.peers))
	for _, p := range r.peers {
		r.progress[p] = &progress{next: r.log.lastIndex() + 1, active: true}
	}
	r.trace(EvBecameLeader, None, 0)
	// Committing an empty entry is how a new leader learns the commit point.
	r.Propose(nil)
	r.needBroadcast = true
}

// ---- replication ----

// replicateTo sends whatever the follower is missing. With heartbeat set it
// always sends something.
func (r *Raft) replicateTo(id NodeID, heartbeat bool) {
	p := r.progress[id]
	for {
		last := r.log.lastIndex()
		canSend := p.next <= last
		switch p.state {
		case probing:
			canSend = canSend && !p.probeSent
		case replicating:
			canSend = canSend && p.next-p.match <= maxInflightEntries
		case snapshotting:
			canSend = false
		}
		if !canSend && !heartbeat {
			return
		}

		prev := p.next - 1
		prevTerm, ok := r.log.term(prev)
		if !ok {
			if p.state == snapshotting {
				// Keep the follower from calling an election while it waits.
				r.sendEarly(Message{Type: MsgApp, To: id, LogIndex: r.log.baseIndex, LogTerm: r.log.baseTerm, Round: r.round})
				return
			}
			s := r.snap
			p.state, p.snapIndex, p.snapTicks = snapshotting, s.Index, 0
			r.trace(EvSnapshotSent, id, s.Index)
			r.sendEarly(Message{Type: MsgSnap, To: id, Snapshot: &s, Round: r.round})
			return
		}

		m := Message{Type: MsgApp, To: id, LogIndex: prev, LogTerm: prevTerm, Commit: r.log.commit, Round: r.round}
		if canSend {
			hi, size := p.next, 0
			for hi <= last && hi-p.next < maxEntriesPerMessage {
				size += len(r.log.entries[hi-r.log.baseIndex-1].Data) + 24
				if size > maxBytesPerMessage && hi > p.next {
					break
				}
				hi++
			}
			m.Entries = r.log.slice(p.next, hi-1)
			if p.state == replicating {
				p.next = hi
			} else {
				p.probeSent = true
			}
		}
		r.sendEarly(m)
		if p.state != replicating || !canSend {
			return
		}
		heartbeat = false
	}
}

func (r *Raft) handleAppend(m Message) {
	resp := Message{Type: MsgAppResp, To: m.From, LogIndex: m.LogIndex, Round: m.Round}

	// Everything we have committed already matches, so skip that part.
	if m.LogIndex < r.log.commit {
		skip := r.log.commit - m.LogIndex
		if uint64(len(m.Entries)) <= skip {
			resp.Match = r.log.commit
			r.sendLate(resp)
			return
		}
		m.Entries = m.Entries[skip:]
		m.LogIndex = r.log.commit
		m.LogTerm, _ = r.log.term(r.log.commit)
	}

	if t, ok := r.log.term(m.LogIndex); !ok || t != m.LogTerm {
		resp.Reject = true
		// Skip back over the whole conflicting term in one round trip.
		hint := min(m.LogIndex-1, r.log.lastIndex())
		if ok {
			for hint > r.log.commit {
				if ht, _ := r.log.term(hint); ht != t {
					break
				}
				hint--
			}
		}
		resp.Hint = max(hint, r.log.commit)
		r.sendLate(resp)
		return
	}

	for i, e := range m.Entries {
		t, ok := r.log.term(e.Index)
		if ok && t == e.Term {
			continue
		}
		if ok {
			r.trace(EvTruncated, m.From, e.Index)
			r.log.truncateFrom(e.Index)
		}
		r.log.append(m.Entries[i:]...)
		break
	}
	resp.Match = m.LogIndex + uint64(len(m.Entries))
	r.log.commit = max(r.log.commit, min(m.Commit, resp.Match))
	r.sendLate(resp)
}

func (r *Raft) handleSnapshot(m Message) {
	s := *m.Snapshot
	resp := Message{Type: MsgAppResp, To: m.From, LogIndex: s.Index, Round: m.Round}
	if s.Index <= r.log.commit {
		resp.Match = r.log.commit
		r.sendLate(resp)
		return
	}
	r.trace(EvSnapshotRecv, m.From, s.Index)
	if t, ok := r.log.term(s.Index); ok && t == s.Term {
		// Our log already contains this point; keep what follows it.
		r.log.entries = append([]Entry(nil), r.log.slice(s.Index+1, r.log.lastIndex())...)
	} else {
		r.log.entries = nil
	}
	r.log.baseIndex, r.log.baseTerm = s.Index, s.Term
	r.log.commit, r.log.applied = s.Index, s.Index
	r.log.stable = s.Index // the driver rewrites whatever follows
	r.snap, r.incoming = s, &s
	resp.Match = s.Index
	r.sendLate(resp)
}

func (r *Raft) handleAppendResp(m Message) {
	p := r.progress[m.From]
	p.active = true
	p.round = max(p.round, m.Round)
	r.confirmReads()

	if m.Reject {
		if m.LogIndex <= p.match || (p.state == probing && m.LogIndex != p.next-1) || p.state == snapshotting {
			return // an old reply, overtaken by newer ones
		}
		p.state, p.probeSent = probing, false
		p.next = max(p.match, min(m.Hint, m.LogIndex-1)) + 1
		r.replicateTo(m.From, false)
		return
	}

	if m.Match > p.match {
		p.match = m.Match
		p.next = max(p.next, p.match+1)
		r.advanceCommit()
	}
	switch p.state {
	case snapshotting:
		if p.match >= p.snapIndex {
			p.state = replicating
			p.next = p.match + 1
		}
	case probing:
		if m.LogIndex == p.next-1 || m.Match >= p.next-1 {
			p.state = replicating
			p.next = p.match + 1
		}
		p.probeSent = false
	}
	r.replicateTo(m.From, false)
}

// advanceCommit commits the newest entry stored by a majority.
func (r *Raft) advanceCommit() {
	match := make([]uint64, 0, len(r.peers)+1)
	match = append(match, r.log.stable) // this server counts only what it has flushed
	for _, id := range r.peers {
		match = append(match, r.progress[id].match)
	}
	slices.Sort(match)
	n := match[len(match)-r.quorum]
	if n <= r.log.commit {
		return
	}
	// Section 5.4.2: only entries of the current term commit by counting.
	if t, _ := r.log.term(n); t != r.hs.Term && !r.cfg.Unsafe.CommitOldTerms {
		return
	}
	r.log.commit = n
	r.needBroadcast = true
	if t, _ := r.log.term(n); t == r.hs.Term {
		for _, id := range r.waitingReads {
			r.queueRead(id)
		}
		r.waitingReads = nil
	}
}

func (r *Raft) confirmReads() {
	n := 0
	for ; n < len(r.reads); n++ {
		acks := 1
		for _, p := range r.progress {
			if p.round >= r.reads[n].round {
				acks++
			}
		}
		if acks < r.quorum {
			break
		}
		r.readyReads = append(r.readyReads, ReadState{ID: r.reads[n].id, Index: r.reads[n].index})
	}
	r.reads = r.reads[n:]
}

// ---- outputs ----

func (r *Raft) sendLate(m Message) {
	m.From, m.Term = r.id, r.hs.Term
	r.late = append(r.late, m)
}

func (r *Raft) sendEarly(m Message) {
	m.From, m.Term = r.id, r.hs.Term
	// Only a leader sends early, and its term and vote were flushed before it
	// could have won. A server that wins and appends in one step is covered by
	// Ready, which holds everything back while the hard state is unsaved.
	r.early = append(r.early, m)
}

// Ready collects pending work. It returns false when there is none.
func (r *Raft) Ready() (Ready, bool) {
	if r.role == Leader {
		if r.needBroadcast {
			r.round++
			r.sinceHeartbeat = 0
		}
		for _, id := range r.peers {
			r.replicateTo(id, r.needBroadcast)
		}
		r.needBroadcast = false
	}

	rd := Ready{Messages: r.late, Reads: r.readyReads, DroppedReads: r.droppedReads, Snapshot: r.incoming}
	if r.hs != r.saved {
		hs := r.hs
		rd.HardState = &hs
		rd.Messages = append(rd.Messages, r.early...)
	} else {
		rd.Early = r.early
	}
	rd.Entries = r.log.slice(r.log.stable+1, r.log.lastIndex())
	rd.Committed = r.log.slice(r.log.applied+1, r.log.commit)

	r.early, r.late, r.readyReads, r.droppedReads, r.incoming = nil, nil, nil, nil, nil
	r.log.applied = r.log.commit
	r.saved = r.hs

	ok := len(rd.Early)+len(rd.Messages)+len(rd.Entries)+len(rd.Committed)+len(rd.Reads)+len(rd.DroppedReads) > 0 ||
		rd.HardState != nil || rd.Snapshot != nil
	return rd, ok
}

// Persisted reports that everything in the last Ready is safely on disk.
func (r *Raft) Persisted(rd Ready) {
	if n := len(rd.Entries); n > 0 {
		r.log.stable = max(r.log.stable, rd.Entries[n-1].Index)
	}
	if r.role == Leader {
		r.advanceCommit()
	}
}

// Compact tells the core that s covers the log. It keeps `trailing` older
// entries in memory so slightly slow followers do not need a full snapshot.
func (r *Raft) Compact(s Snapshot, trailing uint64) {
	assertf(s.Index <= r.log.applied, "snapshot %d is ahead of applied %d", s.Index, r.log.applied)
	if s.Index <= r.snap.Index {
		return
	}
	r.snap = s
	if s.Index > trailing {
		r.log.compact(s.Index - trailing)
	}
}
