// Package raft is Anvil's consensus core, written from the Raft paper
// (Ongaro & Ousterhout, "In Search of an Understandable Consensus Algorithm").
//
// The core is a plain single-threaded state machine. It never starts a
// goroutine, reads a clock, touches a disk or opens a socket. Time arrives as
// calls to Tick, the network arrives as calls to Step, and everything the core
// wants done to the outside world leaves through Ready. That is what lets the
// simulator replay a failure exactly from its seed, and it is the same code
// the real five-process cluster runs.
package raft

import "fmt"

// NodeID identifies a server. Zero means "nobody".
type NodeID uint64

// None is the zero NodeID.
const None NodeID = 0

// Role is what a server currently believes it is.
type Role uint8

// The roles of the Raft paper, plus PreCandidate (section 9.6 of the thesis).
const (
	Follower Role = iota
	PreCandidate
	Candidate
	Leader
)

func (r Role) String() string {
	return [...]string{"follower", "pre-candidate", "candidate", "leader"}[r]
}

// Entry is one slot of the replicated log. A leader appends an empty Data
// entry when it is elected, so Data may be nil.
type Entry struct {
	Index uint64
	Term  uint64
	Data  []byte
}

// HardState is what must reach disk before a server answers any message.
type HardState struct {
	Term uint64
	Vote NodeID
}

// Snapshot replaces every log entry up to and including Index.
type Snapshot struct {
	Index uint64
	Term  uint64
	Data  []byte
}

// MsgType enumerates the messages servers exchange.
type MsgType uint8

// Message types. A heartbeat is a MsgApp with no entries.
const (
	MsgPreVote MsgType = iota
	MsgPreVoteResp
	MsgVote
	MsgVoteResp
	MsgApp
	MsgAppResp
	MsgSnap
)

func (t MsgType) String() string {
	return [...]string{"prevote", "prevote-reply", "vote", "vote-reply", "append", "append-reply", "snapshot"}[t]
}

// Message is the single wire format used between servers.
type Message struct {
	Type MsgType
	From NodeID
	To   NodeID
	Term uint64

	// Vote requests: the candidate's last entry.
	// Append requests: the entry just before Entries.
	// Append replies: LogIndex echoes the request's previous index.
	LogIndex uint64
	LogTerm  uint64

	Entries []Entry
	Commit  uint64

	// Match is the last index a follower has durably stored in agreement with
	// the leader. On a rejection, Hint is where the leader should retry.
	Match  uint64
	Hint   uint64
	Reject bool

	// Round is the leader's ReadIndex round. Followers echo it.
	Round uint64

	Snapshot *Snapshot
}

// ReadState says the read with this ID may be served once Index is applied.
type ReadState struct {
	ID    uint64
	Index uint64
}

// Ready is the work the driver must do. The order matters:
//
//  1. send Early (safe before the disk write, because the leader does not
//     count itself towards a majority until Persisted is called)
//  2. save Snapshot, HardState and Entries, and flush them
//  3. call Persisted
//  4. send Messages
//  5. apply Snapshot, then Committed, then serve Reads
type Ready struct {
	Early     []Message
	HardState *HardState
	Snapshot  *Snapshot
	Entries   []Entry
	Messages  []Message
	Committed []Entry
	Reads     []ReadState
	// DroppedReads could not be confirmed because leadership was lost.
	DroppedReads []uint64
}

// Unsafe removes one safety rule at a time. It exists so the test suite can
// prove that it notices: every field here must make a check fail.
type Unsafe struct {
	// SkipReadIndex lets a leader answer reads without confirming with a
	// majority that it still leads.
	SkipReadIndex bool
	// SkipVoteLogCheck grants votes to candidates whose log is behind.
	SkipVoteLogCheck bool
	// CommitOldTerms commits entries from earlier terms by counting copies,
	// the bug shown in Figure 8 of the paper.
	CommitOldTerms bool
}

// Config configures a Raft core.
type Config struct {
	ID    NodeID
	Peers []NodeID // every server, including ID

	ElectionTicks  int // minimum election timeout; the actual one is 1x to 2x
	HeartbeatTicks int

	// Rand returns a number in [0, n). It is the core's only randomness.
	Rand func(n int) int

	// Restored state.
	HardState HardState
	Snapshot  Snapshot
	Entries   []Entry

	Unsafe Unsafe

	// Trace, if set, receives human-readable state changes.
	Trace func(Event)
}

// EventKind names a traced state change.
type EventKind string

// Events the core reports.
const (
	EvElectionStarted EventKind = "election"
	EvVoteGranted     EventKind = "vote"
	EvBecameLeader    EventKind = "leader"
	EvSteppedDown     EventKind = "stepdown"
	EvTruncated       EventKind = "truncate"
	EvSnapshotSent    EventKind = "snapshot-sent"
	EvSnapshotRecv    EventKind = "snapshot-received"
)

// Event is a traced state change. Peer and Index depend on Kind.
type Event struct {
	Kind  EventKind
	Node  NodeID
	Term  uint64
	Peer  NodeID
	Index uint64
}

const (
	maxEntriesPerMessage = 512
	maxBytesPerMessage   = 1 << 20
	maxInflightEntries   = 8192
)

func assertf(ok bool, format string, args ...any) {
	if !ok {
		panic("raft: " + fmt.Sprintf(format, args...))
	}
}
