// Package sim runs a whole Anvil cluster inside one goroutine with a fake
// clock, a fake network and fake disks. Everything random comes from one seed,
// so any run, including any failure, can be replayed exactly.
package sim

import (
	"container/heap"
	"fmt"
	"hash/fnv"
	"math/rand/v2"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/replica"
	"github.com/navignareddy/anvil/internal/storage"
)

// Time is virtual time in microseconds.
type Time = int64

// Handy units.
const (
	Millisecond Time = 1000
	Second           = 1000 * Millisecond
)

const (
	tickEvery      = 10 * Millisecond
	electionTicks  = 15
	heartbeatTicks = 5
)

// Options describes a run. Two runs with equal Options and equal actions are
// identical.
type Options struct {
	Seed     uint64
	Nodes    int
	Clients  int  // background clients
	Keys     int  // keys the background clients fight over
	Chaos    bool // let the nemesis break things
	MinDelay Time // one-way network delay
	MaxDelay Time
	Loss     float64 // chance that a message is lost
	Dup      float64 // chance that a message arrives twice
	Think    Time    // average pause between a client's operations

	SnapshotEvery uint64
	Unsafe        replica.Unsafe

	// Observe records messages and a readable event story for the console.
	Observe bool
}

// DefaultOptions is the configuration the chaos tests use.
func DefaultOptions(seed uint64) Options {
	return Options{
		Seed: seed, Nodes: 5, Clients: 6, Keys: 3, Chaos: true,
		MinDelay: Millisecond, MaxDelay: 12 * Millisecond, Loss: 0.02, Dup: 0.02,
		Think: 25 * Millisecond, SnapshotEvery: 60,
	}
}

type event struct {
	at  Time
	seq uint64
	run func()
}

type eventQueue []event

func (q eventQueue) Len() int { return len(q) }
func (q eventQueue) Less(i, j int) bool {
	return q[i].at < q[j].at || (q[i].at == q[j].at && q[i].seq < q[j].seq)
}
func (q eventQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *eventQueue) Push(x any)   { *q = append(*q, x.(event)) }
func (q *eventQueue) Pop() any {
	old := *q
	e := old[len(old)-1]
	old[len(old)-1] = event{}
	*q = old[:len(old)-1]
	return e
}

type node struct {
	id     raft.NodeID
	fs     *storage.MemFS
	rep    *replica.Replica // nil while down
	life   int              // counts restarts, so old timers die
	slow   bool
	role   raft.Role
	downAt Time
}

type appliedEntry struct {
	term uint64
	hash uint64
}

// World is a running simulation.
type World struct {
	opts  Options
	now   Time
	queue eventQueue
	seq   uint64
	rng   *rand.Rand
	nodes []*node
	cut   map[[2]raft.NodeID]bool // directed

	clients []*client
	user    *client
	tokens  map[uint64]request
	token   uint64
	history []check.Op

	chaosOff bool

	// Invariants checked on every event, independent of the client history.
	leaders    map[uint64]raft.NodeID
	applied    map[uint64]appliedEntry
	Violations []string

	trace uint64 // fingerprint of everything that happened

	Stats Stats

	flying  map[uint64]*Flight
	flightN uint64
	story   []Story
}

// Stats counts what a run went through.
type Stats struct {
	Crashes, TornFlushes, Blackouts, Partitions, Elections, Snapshots int
	Messages, Dropped                                                 int
	BytesDropped                                                      int
	Failovers                                                         []Time // leader lost until next leader

	leaderLostAt Time
}

// New builds a cluster and starts it at time zero.
func New(o Options) *World {
	w := &World{
		opts: o, rng: rand.New(rand.NewPCG(o.Seed, 0x616e76696c)),
		cut: map[[2]raft.NodeID]bool{}, tokens: map[uint64]request{},
		leaders: map[uint64]raft.NodeID{}, applied: map[uint64]appliedEntry{},
		flying: map[uint64]*Flight{},
	}
	w.Stats.leaderLostAt = -1
	for i := 1; i <= o.Nodes; i++ {
		n := &node{id: raft.NodeID(i), fs: storage.NewMemFS()}
		w.nodes = append(w.nodes, n)
	}
	for _, n := range w.nodes {
		w.boot(n)
	}
	w.user = w.newClient(0)
	for i := 1; i <= o.Clients; i++ {
		c := w.newClient(i)
		w.clients = append(w.clients, c)
		w.after(w.between(0, 400*Millisecond), c.next)
	}
	if o.Chaos {
		w.after(w.between(400*Millisecond, Second), w.nemesis)
	}
	return w
}

// Now returns virtual time.
func (w *World) Now() Time { return w.now }

// History returns every client operation so far.
func (w *World) History() []check.Op { return w.history }

// Fingerprint identifies the exact sequence of events.
func (w *World) Fingerprint() uint64 { return w.trace }

func (w *World) after(d Time, f func()) {
	w.seq++
	heap.Push(&w.queue, event{w.now + d, w.seq, f})
}

// AdvanceTo runs every event up to and including time t.
func (w *World) AdvanceTo(t Time) {
	for len(w.queue) > 0 && w.queue[0].at <= t {
		e := heap.Pop(&w.queue).(event)
		w.now = e.at
		e.run()
	}
	w.now = max(w.now, t)
}

func (w *World) between(lo, hi Time) Time { return lo + w.rng.Int64N(hi-lo+1) }
func (w *World) chance(p float64) bool    { return w.rng.Float64() < p }

func (w *World) record(kind, a, b uint64) {
	for _, v := range [...]uint64{uint64(w.now), kind, a, b} {
		w.trace = (w.trace ^ v) * 1099511628211
	}
}

func (w *World) violate(format string, args ...any) {
	if len(w.Violations) < 20 {
		w.Violations = append(w.Violations, fmt.Sprintf("%.3fs: ", float64(w.now)/float64(Second))+fmt.Sprintf(format, args...))
	}
}

func (w *World) node(id raft.NodeID) *node {
	if id < 1 || int(id) > len(w.nodes) {
		return nil
	}
	return w.nodes[id-1]
}

// ---- servers ----

func (w *World) boot(n *node) {
	n.life++
	life := n.life
	n.role = raft.Follower
	n.fs.PowerOn()
	peers := make([]raft.NodeID, len(w.nodes))
	for i, p := range w.nodes {
		peers[i] = p.id
	}
	src := rand.New(rand.NewPCG(w.opts.Seed+uint64(n.id)<<32, uint64(life)))
	rep, err := replica.Open(replica.Config{
		Raft: raft.Config{
			ID: n.id, Peers: peers, ElectionTicks: electionTicks, HeartbeatTicks: heartbeatTicks,
			Rand: src.IntN, Trace: func(e raft.Event) { w.onRaftEvent(n, e) },
		},
		FS: n.fs, SnapshotEvery: w.opts.SnapshotEvery, KeepEntries: 20, Unsafe: w.opts.Unsafe,
		Send:    w.send,
		Reply:   func(r replica.Reply) { w.reply(n.id, r) },
		Applied: func(e raft.Entry, _ *kv.Command, _ kv.Result) { w.onApply(n, e) },
	})
	if err != nil {
		w.violate("N%d could not restart: %v", n.id, err)
		return
	}
	n.rep = rep
	period := tickEvery * w.between(96, 104) / 100 // clocks drift
	var tick func()
	tick = func() {
		if n.life != life || n.rep == nil {
			return
		}
		w.drive(n, func(r *replica.Replica) { r.Tick() })
		w.after(period, tick)
	}
	w.after(w.between(0, tickEvery), tick)
}

// drive runs f on a live server and performs the work it produced.
func (w *World) drive(n *node, f func(*replica.Replica)) {
	if n.rep == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			w.violate("N%d stopped: %v", n.id, p)
			w.crash(n)
		}
	}()
	f(n.rep)
	if err := n.rep.Flush(); err != nil {
		if err != storage.ErrPowerLoss {
			w.violate("N%d failed: %v", n.id, err)
		} else {
			w.Stats.TornFlushes++
		}
		w.crash(n)
		return
	}
	n.role = n.rep.Status().Role
}

func (w *World) crash(n *node) {
	if n.rep == nil {
		return
	}
	n.rep = nil
	n.life++
	n.downAt = w.now
	before := n.fs.BytesDropped
	n.fs.PowerLoss(w.rng.IntN)
	lost := n.fs.BytesDropped - before
	w.Stats.BytesDropped += lost
	w.Stats.Crashes++
	w.record(1, uint64(n.id), 0)
	if n.role == raft.Leader {
		w.leaderLost()
	}
	n.role = raft.Follower
	w.tell(Story{Kind: "crash", Node: n.id, Lost: lost})
}

func (w *World) leaderLost() {
	if w.Stats.leaderLostAt < 0 {
		w.Stats.leaderLostAt = w.now
	}
}

func (w *World) onRaftEvent(n *node, e raft.Event) {
	w.record(2, uint64(n.id)<<32|e.Term, uint64(len(e.Kind)))
	switch e.Kind {
	case raft.EvElectionStarted:
		w.Stats.Elections++
	case raft.EvBecameLeader:
		if prev, ok := w.leaders[e.Term]; ok && prev != n.id {
			w.violate("two leaders in term %d: N%d and N%d", e.Term, prev, n.id)
		}
		w.leaders[e.Term] = n.id
		if at := w.Stats.leaderLostAt; at >= 0 {
			w.Stats.Failovers = append(w.Stats.Failovers, w.now-at)
			w.Stats.leaderLostAt = -1
		}
	case raft.EvSnapshotRecv:
		w.Stats.Snapshots++
	}
	w.tell(Story{Kind: string(e.Kind), Node: n.id, Peer: e.Peer, Term: e.Term, Index: e.Index})
}

// onApply checks State Machine Safety: no two servers may ever apply
// different entries at the same index.
func (w *World) onApply(n *node, e raft.Entry) {
	h := fnv.New64a()
	h.Write(e.Data)
	got := appliedEntry{e.Term, h.Sum64()}
	if want, ok := w.applied[e.Index]; ok && want != got {
		w.violate("N%d applied a different entry at index %d (term %d, others had term %d)", n.id, e.Index, got.term, want.term)
		return
	}
	w.applied[e.Index] = got
}

// ---- network ----

func (w *World) delay(a, b raft.NodeID) Time {
	d := w.between(w.opts.MinDelay, w.opts.MaxDelay)
	for _, id := range [...]raft.NodeID{a, b} {
		if n := w.node(id); n != nil && n.slow {
			d += 6 * w.opts.MaxDelay
		}
	}
	return d
}

func (w *World) send(m raft.Message) {
	w.Stats.Messages++
	copies := 1
	if w.chance(w.opts.Dup) {
		copies = 2
	}
	for ; copies > 0; copies-- {
		d := w.delay(m.From, m.To)
		lost := w.cut[[2]raft.NodeID{m.From, m.To}] || w.chance(w.opts.Loss)
		f := w.launch(Flight{
			From: m.From, To: m.To, Kind: m.Type.String(), Entries: len(m.Entries),
			Reject: m.Reject, Lost: lost, Sent: w.now, Arrives: w.now + d,
		})
		if lost {
			w.Stats.Dropped++
			if f != 0 {
				w.after(d, func() { delete(w.flying, f) })
			}
			continue
		}
		w.after(d, func() {
			delete(w.flying, f)
			if w.cut[[2]raft.NodeID{m.From, m.To}] {
				w.Stats.Dropped++
				return
			}
			w.record(3, uint64(m.From)<<32|uint64(m.To), uint64(m.Type)<<48|m.Term<<24|m.LogIndex)
			w.drive(w.node(m.To), func(r *replica.Replica) { r.Step(m) })
		})
	}
}
