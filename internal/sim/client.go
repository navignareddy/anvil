package sim

import (
	"fmt"
	"slices"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/replica"
)

const (
	attemptTimeout = 350 * Millisecond
	giveUpAfter    = 3 * Second
	userGivesUp    = 10 * Second
)

// client issues one operation at a time and retries it, with the same request
// ID, until it gets an answer or gives up. Clients can reach every server,
// including one that is cut off from the others. That is the case that
// exposes stale reads.
type client struct {
	w       *World
	id      int
	seq     uint64
	target  raft.NodeID
	op      int // index into history, or -1 when idle
	attempt int
	started Time
	queue   []kv.Command // user only
	seen    map[string]string
	stopped bool
}

type request struct {
	c           *client
	op, attempt int
}

func (w *World) newClient(id int) *client {
	return &client{w: w, id: id, op: -1, target: raft.NodeID(1 + w.rng.IntN(len(w.nodes))), seen: map[string]string{}}
}

// next starts a random operation. Background clients loop on it forever.
func (c *client) next() {
	w := c.w
	if c.stopped {
		return
	}
	key := fmt.Sprintf("cart:%d", 1+w.rng.IntN(w.opts.Keys))
	cmd := kv.Command{Op: kv.Get, Key: key}
	fresh := fmt.Sprintf("c%d-%d", c.id, c.seq+1)
	switch p := w.rng.IntN(100); {
	case p < 45:
	case p < 80:
		cmd.Op, cmd.Value = kv.Put, fresh
	case p < 85:
		cmd.Op = kv.Delete
	default:
		cmd.Op, cmd.Value, cmd.Expect = kv.CAS, fresh, c.seen[key]
	}
	c.start(cmd)
}

func (c *client) start(cmd kv.Command) {
	if cmd.Op != kv.Get {
		c.seq++
		cmd.Client, cmd.Seq = uint64(c.id)+1, c.seq
	}
	c.op = len(c.w.history)
	c.started = c.w.now
	c.w.history = append(c.w.history, check.Op{Client: c.id, Cmd: cmd, Call: c.w.now})
	c.try(0)
}

// try sends the current operation after a pause.
func (c *client) try(pause Time) {
	w := c.w
	c.attempt++
	op, attempt := c.op, c.attempt
	w.after(pause, func() {
		if c.op != op || c.attempt != attempt {
			return
		}
		limit := giveUpAfter
		if c.id == 0 {
			limit = userGivesUp
		}
		if w.now-c.started > limit {
			c.finish(check.Unknown, kv.Result{})
			return
		}
		w.token++
		token := w.token
		w.tokens[token] = request{c, op, attempt}
		target, d := c.target, w.delay(c.target, 0)
		lost := w.chance(w.opts.Loss)
		if c.id == 0 {
			f := w.launch(Flight{To: target, Kind: "request", Lost: lost, Sent: w.now, Arrives: w.now + d})
			w.after(d, func() { delete(w.flying, f) })
		}
		if !lost {
			cmd := w.history[op].Cmd
			w.after(d, func() {
				w.record(4, uint64(target), token)
				w.drive(w.node(target), func(r *replica.Replica) { r.Submit(token, cmd) })
			})
		}
		w.after(attemptTimeout+2*d, func() {
			if c.op == op && c.attempt == attempt {
				c.rotate()
				c.try(0)
			}
		})
	})
}

func (c *client) rotate() {
	c.target = raft.NodeID(int(c.target)%len(c.w.nodes) + 1)
}

func (w *World) reply(from raft.NodeID, r replica.Reply) {
	req, ok := w.tokens[r.Token]
	if !ok {
		return
	}
	delete(w.tokens, r.Token)
	d := w.delay(from, 0)
	lost := w.chance(w.opts.Loss)
	c := req.c
	if c.id == 0 {
		f := w.launch(Flight{From: from, Kind: "answer", Lost: lost, Reject: r.Status != replica.Done, Sent: w.now, Arrives: w.now + d})
		w.after(d, func() { delete(w.flying, f) })
	}
	if lost {
		return
	}
	w.after(d, func() {
		if c.op != req.op {
			return
		}
		switch r.Status {
		case replica.Done:
			if r.Result.Expired {
				c.finish(check.Unknown, r.Result)
				return
			}
			c.target = from
			c.finish(check.OK, r.Result)
		default:
			if c.attempt != req.attempt {
				return
			}
			if r.Leader != raft.None && r.Leader != from {
				c.target = r.Leader
			} else {
				c.rotate()
			}
			c.try(w.between(5*Millisecond, 40*Millisecond))
		}
	})
}

func (c *client) finish(o check.Outcome, res kv.Result) {
	w := c.w
	h := &w.history[c.op]
	h.Return, h.Outcome, h.Result = w.now, o, res
	if o == check.OK {
		switch {
		case h.Cmd.Op == kv.Get, h.Cmd.Op == kv.CAS && !res.OK:
			c.seen[h.Cmd.Key] = res.Value
		case h.Cmd.Op != kv.Delete:
			c.seen[h.Cmd.Key] = h.Cmd.Value
		}
	}
	c.op = -1
	if c.id == 0 {
		if len(c.queue) > 0 {
			cmd := c.queue[0]
			c.queue = c.queue[1:]
			c.start(cmd)
		}
		return
	}
	w.after(w.between(1, 2*w.opts.Think), c.next)
}

// ---- things a visitor or the nemesis can do ----

// Do queues an operation from the visitor.
func (w *World) Do(cmd kv.Command) {
	if w.user.op >= 0 {
		w.user.queue = append(w.user.queue, cmd)
		return
	}
	w.user.start(cmd)
}

// Crash cuts a server's power.
func (w *World) Crash(id raft.NodeID) {
	if n := w.node(id); n != nil {
		w.crash(n)
	}
}

// CrashDuringFlush cuts power in the middle of the server's next disk flush.
func (w *World) CrashDuringFlush(id raft.NodeID) {
	if n := w.node(id); n != nil && n.rep != nil {
		n.fs.SyncsUntilPowerLoss = 1
	}
}

// Blackout cuts power to every server at once.
func (w *World) Blackout() {
	w.Stats.Blackouts++
	for _, n := range w.nodes {
		w.crash(n)
	}
}

// Restart powers a server on. It recovers from its disk.
func (w *World) Restart(id raft.NodeID) {
	if n := w.node(id); n != nil && n.rep == nil {
		w.record(5, uint64(id), 0)
		w.boot(n)
		w.tell(Story{Kind: "restart", Node: id})
	}
}

// RestartAll powers on every server that is down.
func (w *World) RestartAll() {
	for _, n := range w.nodes {
		w.Restart(n.id)
	}
}

// Isolate cuts every link between group and the other servers.
func (w *World) Isolate(group []raft.NodeID) {
	w.Stats.Partitions++
	for _, a := range w.nodes {
		for _, b := range w.nodes {
			if slices.Contains(group, a.id) != slices.Contains(group, b.id) {
				w.cut[[2]raft.NodeID{a.id, b.id}] = true
			}
		}
	}
	if len(group) > 0 {
		w.tell(Story{Kind: "partition", Node: group[0], Group: group})
	}
}

// SetLink cuts or repairs one link in both directions.
func (w *World) SetLink(a, b raft.NodeID, cut bool) {
	if a == b || w.node(a) == nil || w.node(b) == nil {
		return
	}
	for _, l := range [][2]raft.NodeID{{a, b}, {b, a}} {
		if cut {
			w.cut[l] = true
		} else {
			delete(w.cut, l)
		}
	}
	kind := "link-repaired"
	if cut {
		kind = "link-cut"
	}
	w.tell(Story{Kind: kind, Node: a, Peer: b})
}

// Heal repairs the whole network.
func (w *World) Heal() {
	if len(w.cut) > 0 {
		clear(w.cut)
		w.tell(Story{Kind: "heal"})
	}
}

// SetSlow makes a server's network connection slow or normal.
func (w *World) SetSlow(id raft.NodeID, slow bool) {
	n := w.node(id)
	if n == nil || n.slow == slow {
		return
	}
	n.slow = slow
	kind := "slow-off"
	if slow {
		kind = "slow-on"
	}
	w.tell(Story{Kind: kind, Node: id})
}

// Leader returns the live leader with the highest term, or zero.
func (w *World) Leader() raft.NodeID {
	var best raft.NodeID
	var term uint64
	for _, n := range w.nodes {
		if n.rep != nil {
			if st := n.rep.Status(); st.Role == raft.Leader && st.Term > term {
				best, term = n.id, st.Term
			}
		}
	}
	return best
}

func (w *World) anyNode() raft.NodeID {
	if l := w.Leader(); l != raft.None && w.chance(0.5) {
		return l // leaders are the interesting target
	}
	return raft.NodeID(1 + w.rng.IntN(len(w.nodes)))
}

// nemesis breaks one random thing, then schedules itself again.
func (w *World) nemesis() {
	if w.chaosOff {
		return
	}
	switch p := w.rng.IntN(100); {
	case p < 20:
		w.crashFor(w.anyNode(), false)
	case p < 35:
		w.crashFor(w.anyNode(), true)
	case p < 40:
		w.Blackout()
		for _, n := range w.nodes {
			id := n.id
			w.after(w.between(50*Millisecond, 500*Millisecond), func() { w.Restart(id) })
		}
	case p < 55:
		w.Isolate([]raft.NodeID{w.anyNode()})
	case p < 65:
		perm := w.rng.Perm(len(w.nodes))
		w.Isolate([]raft.NodeID{raft.NodeID(perm[0] + 1), raft.NodeID(perm[1] + 1)})
	case p < 72: // a link that works in one direction only
		a, b := w.anyNode(), w.anyNode()
		if a != b {
			w.cut[[2]raft.NodeID{a, b}] = true
		}
	case p < 80:
		id := w.anyNode()
		w.SetSlow(id, true)
		w.after(w.between(200*Millisecond, 1500*Millisecond), func() { w.SetSlow(id, false) })
	default:
		w.Heal()
	}
	w.after(w.between(100*Millisecond, 700*Millisecond), w.nemesis)
}

func (w *World) crashFor(id raft.NodeID, midFlush bool) {
	if midFlush {
		w.CrashDuringFlush(id)
	} else {
		w.Crash(id)
	}
	w.after(w.between(100*Millisecond, 1500*Millisecond), func() { w.Restart(id) })
}

// StopChaos ends all faults and brings every server back.
func (w *World) StopChaos() {
	w.chaosOff = true
	w.opts.Loss, w.opts.Dup = 0, 0
	w.Heal()
	for _, n := range w.nodes {
		w.SetSlow(n.id, false)
		n.fs.SyncsUntilPowerLoss = 0
	}
	w.RestartAll()
}

// StopClients lets current operations finish but starts no new ones.
func (w *World) StopClients() {
	for _, c := range w.clients {
		c.stopped = true
	}
}
