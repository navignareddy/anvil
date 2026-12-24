package sim

import (
	"fmt"
	"slices"

	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/view"
)

func keyName(i int) string { return fmt.Sprintf("cart:%d", i) }

// Aliases keep the simulator readable; the types are shared with the gateway.
type (
	Flight = view.Flight
	Story  = view.Story
)

func (w *World) launch(f Flight) uint64 {
	if !w.opts.Observe {
		return 0
	}
	w.flightN++
	f.ID = w.flightN
	w.flying[f.ID] = &f
	return f.ID
}

func (w *World) tell(s Story) {
	if w.opts.Observe {
		s.At = w.now
		w.story = append(w.story, s)
	}
}

// Frame captures the present. storyFrom skips events the caller already has.
func (w *World) Frame(storyFrom, logTail int) view.Frame {
	f := view.Frame{Now: w.now, StoryFrom: min(storyFrom, len(w.story)), Violations: w.Violations, Flights: []Flight{}, User: []view.UserOp{}}
	f.Story = append([]Story{}, w.story[f.StoryFrom:]...)
	for _, n := range w.nodes {
		v := view.Node{ID: n.id, Slow: n.slow, Role: "down", Log: []view.Slot{}, CutFrom: []raft.NodeID{}}
		for _, p := range w.nodes {
			if w.cut[[2]raft.NodeID{n.id, p.id}] {
				v.CutFrom = append(v.CutFrom, p.id)
			}
		}
		if n.rep != nil {
			st := n.rep.Status()
			v.Up, v.Role, v.Term, v.Leader, v.Votes = true, st.Role.String(), st.Term, st.Leader, st.Votes
			v.Commit, v.Last, v.Snap, v.Keys = st.Commit, st.LastIndex, st.SnapIndex, n.rep.Store().Len()
			v.Log = view.Log(n.rep.Tail(logTail))
		}
		f.Nodes = append(f.Nodes, v)
	}
	for _, fl := range w.flying {
		f.Flights = append(f.Flights, *fl)
	}
	slices.SortFunc(f.Flights, func(a, b Flight) int { return int(a.ID) - int(b.ID) })
	n := 0
	for i, o := range w.history {
		switch o.Outcome {
		case 1:
			f.Confirmed++
		case 2:
			f.Unknown++
		}
		if o.Client != 0 {
			continue
		}
		n++
		u := view.UserOp{N: n, Op: o.Cmd.Op.String(), Key: o.Cmd.Key, Value: o.Cmd.Value, State: "waiting", At: o.Call}
		switch o.Outcome {
		case 1:
			u.State, u.Found, u.Answer, u.Took = "ok", o.Result.OK, o.Result.Value, o.Return-o.Call
		case 2:
			u.State, u.Took = "unknown", o.Return-o.Call
		default:
			if w.user.op == i {
				u.Attempt = w.user.attempt
			}
			u.Took = w.now - o.Call
		}
		f.User = append(f.User, u)
	}
	if len(f.User) > 40 {
		f.User = f.User[len(f.User)-40:]
	}
	return f
}
