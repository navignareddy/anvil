// Package replica joins consensus, disk and state machine into one server.
//
// A Replica is still single-threaded and event-driven. The simulator and the
// real server both drive it, so chaos tests exercise the shipped code.
package replica

import (
	"fmt"

	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/storage"
)

// Status says how a client request ended.
type Status uint8

const (
	// Done means the request took effect and Result is valid.
	Done Status = iota
	// NotLeader means the request had no effect. Try another server.
	NotLeader
	// Unknown means a write may or may not take effect later. Retrying with
	// the same request ID is safe.
	Unknown
)

// Reply answers the request with the same Token.
type Reply struct {
	Token  uint64
	Status Status
	Leader raft.NodeID
	Result kv.Result
}

// Unsafe collects every safety rule the tests can switch off.
type Unsafe struct {
	raft.Unsafe
	SkipFlush bool // confirm writes before they are on disk
	SkipDedup bool // apply a retried write again
}

// Config configures a Replica.
type Config struct {
	Raft raft.Config // HardState, Snapshot and Entries are filled from disk
	FS   storage.FS

	SnapshotEvery uint64 // entries between snapshots
	KeepEntries   uint64 // older entries kept in memory for slow followers

	Send  func(raft.Message)
	Reply func(Reply)
	// Applied, if set, observes every applied entry.
	Applied func(e raft.Entry, c *kv.Command, r kv.Result)
	OnFlush func(func() error) error

	Unsafe Unsafe
}

type proposal struct {
	term, token uint64
}

// Replica is one server. It is not safe for concurrent use.
type Replica struct {
	cfg     Config
	raft    *raft.Raft
	wal     *storage.WAL
	store   *kv.Store
	applied raft.Entry // newest applied entry, without data
	snapped uint64
	pending map[uint64]proposal // by log index
	reads   map[uint64]string   // token to key
}

// Open recovers a server from its disk.
func Open(cfg Config) (*Replica, error) {
	wal, st, err := storage.Open(cfg.FS, storage.Options{NoFlush: cfg.Unsafe.SkipFlush, OnFlush: cfg.OnFlush})
	if err != nil {
		return nil, fmt.Errorf("open log: %w", err)
	}
	r := &Replica{cfg: cfg, wal: wal, store: kv.New(), pending: map[uint64]proposal{}, reads: map[uint64]string{}}
	r.store.SkipDedup = cfg.Unsafe.SkipDedup
	if st.Snapshot.Index > 0 {
		if err := r.store.Restore(st.Snapshot.Data); err != nil {
			return nil, err
		}
		r.applied = raft.Entry{Index: st.Snapshot.Index, Term: st.Snapshot.Term}
		r.snapped = st.Snapshot.Index
	}
	rc := cfg.Raft
	rc.HardState, rc.Snapshot, rc.Entries = st.HardState, st.Snapshot, st.Entries
	rc.Unsafe = cfg.Unsafe.Unsafe
	r.raft = raft.New(rc)
	return r, nil
}

// Close releases the disk.
func (r *Replica) Close() error { return r.wal.Close() }

// Status describes the consensus state.
func (r *Replica) Status() raft.Status { return r.raft.Status() }

// Tail returns the newest log entries.
func (r *Replica) Tail(n int) []raft.Entry { return r.raft.Tail(n) }

// Store exposes the state machine for inspection only.
func (r *Replica) Store() *kv.Store { return r.store }

// Tick advances time.
func (r *Replica) Tick() { r.raft.Tick() }

// Step delivers a message from another server.
func (r *Replica) Step(m raft.Message) { r.raft.Step(m) }

// Submit starts a client request. Its Reply comes during a later Flush, or
// immediately if this server does not lead.
func (r *Replica) Submit(token uint64, c kv.Command) {
	if c.Op == kv.Get {
		if r.raft.Read(token) {
			r.reads[token] = c.Key
			return
		}
	} else if index, term, ok := r.raft.Propose(c.Encode()); ok {
		r.pending[index] = proposal{term, token}
		return
	}
	r.cfg.Reply(Reply{Token: token, Status: NotLeader, Leader: r.raft.Status().Leader})
}

// Flush performs all pending work. An error means the disk failed; the server
// must stop, because it can no longer keep promises.
func (r *Replica) Flush() error {
	for {
		rd, ok := r.raft.Ready()
		if !ok {
			break
		}
		for _, m := range rd.Early {
			r.cfg.Send(m)
		}
		if err := r.persist(rd); err != nil {
			return err
		}
		r.raft.Persisted(rd)
		for _, m := range rd.Messages {
			r.cfg.Send(m)
		}
		for _, e := range rd.Committed {
			if err := r.apply(e); err != nil {
				return err
			}
		}
		for _, rs := range rd.Reads {
			// Committed entries were applied above, so the state is at least
			// as new as rs.Index.
			v, found := r.store.Get(r.reads[rs.ID])
			delete(r.reads, rs.ID)
			r.cfg.Reply(Reply{Token: rs.ID, Result: kv.Result{OK: found, Value: v}})
		}
		for _, id := range rd.DroppedReads {
			delete(r.reads, id)
			r.cfg.Reply(Reply{Token: id, Status: NotLeader, Leader: r.raft.Status().Leader})
		}
	}
	r.abandonIfDeposed()
	return r.maybeSnapshot()
}

func (r *Replica) persist(rd raft.Ready) error {
	if s := rd.Snapshot; s != nil {
		if rd.HardState != nil {
			if err := r.wal.Save(rd.HardState, nil); err != nil {
				return err
			}
		}
		if err := r.wal.SaveSnapshot(*s, rd.Entries); err != nil {
			return err
		}
		if err := r.store.Restore(s.Data); err != nil {
			return err
		}
		r.applied = raft.Entry{Index: s.Index, Term: s.Term}
		r.snapped = s.Index
		return nil
	}
	return r.wal.Save(rd.HardState, rd.Entries)
}

func (r *Replica) apply(e raft.Entry) error {
	if e.Index != r.applied.Index+1 {
		return fmt.Errorf("replica: applying %d after %d", e.Index, r.applied.Index)
	}
	r.applied = raft.Entry{Index: e.Index, Term: e.Term}
	var cmd *kv.Command
	var res kv.Result
	if len(e.Data) > 0 {
		c, err := kv.DecodeCommand(e.Data)
		if err != nil {
			return err
		}
		cmd, res = &c, r.store.Apply(e.Index, c)
	}
	if p, ok := r.pending[e.Index]; ok {
		delete(r.pending, e.Index)
		if p.term == e.Term {
			r.cfg.Reply(Reply{Token: p.token, Result: res})
		} else {
			r.cfg.Reply(Reply{Token: p.token, Status: Unknown})
		}
	}
	if r.cfg.Applied != nil {
		r.cfg.Applied(e, cmd, res)
	}
	return nil
}

// abandonIfDeposed answers writes stranded by a lost leadership.
func (r *Replica) abandonIfDeposed() {
	if len(r.pending) == 0 {
		return
	}
	st := r.raft.Status()
	for _, index := range sortedIndexes(r.pending) {
		p := r.pending[index]
		if st.Role != raft.Leader || p.term != st.Term {
			delete(r.pending, index)
			r.cfg.Reply(Reply{Token: p.token, Status: Unknown, Leader: st.Leader})
		}
	}
}

func (r *Replica) maybeSnapshot() error {
	if r.cfg.SnapshotEvery == 0 || r.applied.Index < r.snapped+r.cfg.SnapshotEvery {
		return nil
	}
	s := raft.Snapshot{Index: r.applied.Index, Term: r.applied.Term, Data: r.store.Snapshot()}
	st := r.raft.Status()
	if err := r.wal.SaveSnapshot(s, r.raft.Tail(int(st.LastIndex-s.Index))); err != nil {
		return err
	}
	r.snapped = s.Index
	r.raft.Compact(s, r.cfg.KeepEntries)
	return nil
}
