// Package session is the console's private cluster: a simulated world plus the
// list of everything the visitor did to it. Because the simulator is
// deterministic, that list is enough to rewind, branch, or share a run.
package session

import (
	"fmt"
	"slices"
	"time"

	"github.com/navignareddy/anvil/internal/check"
	"github.com/navignareddy/anvil/internal/kv"
	"github.com/navignareddy/anvil/internal/raft"
	"github.com/navignareddy/anvil/internal/sim"
	"github.com/navignareddy/anvil/internal/view"
)

// Setup chooses the world.
type Setup struct {
	Seed uint64 `json:"seed"`
	// Lab uses the chaos test configuration, with random faults, instead of
	// the calm cluster the console starts with.
	Lab   bool   `json:"lab,omitempty"`
	Break string `json:"break,omitempty"` // a rule from sim.Bugs to remove
}

// Action is one thing the visitor did.
type Action struct {
	At    sim.Time      `json:"at"`
	Do    string        `json:"do"`
	Node  raft.NodeID   `json:"node,omitempty"`
	Peer  raft.NodeID   `json:"peer,omitempty"`
	Group []raft.NodeID `json:"group,omitempty"`
	On    bool          `json:"on,omitempty"`
	Key   string        `json:"key,omitempty"`
	Value string        `json:"value,omitempty"`
}

// Recording is a complete, shareable run.
type Recording struct {
	Setup   Setup    `json:"setup"`
	Actions []Action `json:"actions"`
	Until   sim.Time `json:"until"`
}

// Session is a running world. It is not safe for concurrent use.
type Session struct {
	rec   Recording
	world *sim.World
}

func options(s Setup) (sim.Options, error) {
	o := sim.DefaultOptions(s.Seed)
	if !s.Lab {
		o.Clients, o.Keys, o.Chaos = 2, 3, false
		o.MinDelay, o.MaxDelay = 14*sim.Millisecond, 30*sim.Millisecond
		o.Loss, o.Dup = 0, 0
		o.Think, o.SnapshotEvery = 260*sim.Millisecond, 60
	}
	o.Observe = true
	if s.Break != "" {
		b, ok := sim.FindBug(s.Break)
		if !ok {
			return o, fmt.Errorf("unknown rule %q", s.Break)
		}
		b.Enable(&o.Unsafe)
	}
	return o, nil
}

// New starts a fresh world.
func New(s Setup) (*Session, error) { return Load(Recording{Setup: s}) }

// Load replays a recording up to its end.
func Load(r Recording) (*Session, error) {
	o, err := options(r.Setup)
	if err != nil {
		return nil, err
	}
	s := &Session{rec: Recording{Setup: r.Setup}, world: sim.New(o)}
	for _, a := range r.Actions {
		if a.At < s.world.Now() || a.At > r.Until {
			return nil, fmt.Errorf("action %q is out of order", a.Do)
		}
		s.world.AdvanceTo(a.At)
		if err := s.Act(a); err != nil {
			return nil, err
		}
	}
	s.world.AdvanceTo(r.Until)
	return s, nil
}

// Act performs an action now and records it.
func (s *Session) Act(a Action) error {
	w := s.world
	a.At = w.Now()
	if len(a.Key) > 64 || len(a.Value) > 256 {
		return fmt.Errorf("keys may have 64 bytes and values 256")
	}
	switch a.Do {
	case "kill":
		w.Crash(a.Node)
	case "restart":
		w.Restart(a.Node)
	case "slow":
		w.SetSlow(a.Node, a.On)
	case "isolate":
		w.Isolate(a.Group)
	case "link":
		w.SetLink(a.Node, a.Peer, a.On)
	case "heal":
		w.Heal()
	case "blackout":
		w.Blackout()
	case "restore":
		w.Heal()
		for i := range 5 {
			w.SetSlow(raft.NodeID(i+1), false)
		}
		w.RestartAll()
	case "put":
		w.Do(kv.Command{Op: kv.Put, Key: a.Key, Value: a.Value})
	case "get":
		w.Do(kv.Command{Op: kv.Get, Key: a.Key})
	case "delete":
		w.Do(kv.Command{Op: kv.Delete, Key: a.Key})
	default:
		return fmt.Errorf("unknown action %q", a.Do)
	}
	s.rec.Actions = append(s.rec.Actions, a)
	return nil
}

// Frame advances to t and describes the world.
func (s *Session) Frame(t sim.Time, storyFrom, logTail int) view.Frame {
	s.world.AdvanceTo(t)
	return s.world.Frame(storyFrom, logTail)
}

// Recording returns the run so far.
func (s *Session) Recording() Recording {
	r := s.rec
	r.Actions = slices.Clone(r.Actions)
	r.Until = s.world.Now()
	return r
}

// Rewind returns the session as it was at time t. What happened later is
// forgotten, so continuing from there makes a new branch.
func (s *Session) Rewind(t sim.Time) (*Session, error) {
	r := s.Recording()
	r.Until = max(0, min(t, r.Until))
	r.Actions = slices.DeleteFunc(r.Actions, func(a Action) bool { return a.At > r.Until })
	return Load(r)
}

// ---- verdicts, in a form the browser can show ----

// Line is one operation in plain words.
type Line struct {
	Client int      `json:"client"`
	Call   sim.Time `json:"call"`
	Return sim.Time `json:"return"` // zero when there was no answer
	Text   string   `json:"text"`
	Op     string   `json:"op"`
	Value  string   `json:"value"`
	Bad    bool     `json:"bad"`
}

// Verdict is a checked history.
type Verdict struct {
	Linearizable bool     `json:"linearizable"`
	TimedOut     bool     `json:"timedOut"`
	Confirmed    int      `json:"confirmed"`
	Unknown      int      `json:"unknown"`
	Key          string   `json:"key,omitempty"`
	Lines        []Line   `json:"lines,omitempty"`
	Allowed      []string `json:"allowed,omitempty"`
	Broken       []string `json:"broken,omitempty"`
}

func newVerdict(h []check.Op, v check.Verdict, broken []string) Verdict {
	out := Verdict{Linearizable: v.Linearizable, TimedOut: v.TimedOut, Broken: broken}
	out.Confirmed, out.Unknown = check.Counts(h)
	if v.Violation == nil {
		return out
	}
	x := v.Violation
	out.Key, out.Allowed = x.Key, x.Allowed
	line := func(o check.Op, bad bool) Line {
		l := Line{Client: o.Client, Call: o.Call, Text: check.Describe(o), Op: o.Cmd.Op.String(), Value: o.Cmd.Value, Bad: bad}
		if o.Outcome == check.OK {
			l.Return = o.Return
		}
		if o.Cmd.Op == kv.Get {
			l.Value = o.Result.Value
		}
		return l
	}
	ctx := x.Context
	for _, o := range ctx[max(0, len(ctx)-7):] {
		out.Lines = append(out.Lines, line(o, false))
	}
	out.Lines = append(out.Lines, line(x.Culprit, true))
	return out
}

// Check judges every operation so far, the visitor's and the background
// clients'.
func (s *Session) Check() Verdict {
	h := s.world.History()
	return newVerdict(h, check.History(h, 10*time.Second), s.world.Violations)
}

// LabResult is one chaos run in the safety lab.
type LabResult struct {
	Seed       uint64  `json:"seed"`
	Passed     bool    `json:"passed"`
	Crashes    int     `json:"crashes"`
	Partitions int     `json:"partitions"`
	Elections  int     `json:"elections"`
	Verdict    Verdict `json:"verdict"`
}

// LabSeconds is the length of a lab run's chaos phase in virtual seconds.
const LabSeconds = 12

// Lab executes one full chaos run, exactly as "anvil check" does.
func Lab(seed uint64, rule string) (LabResult, error) {
	o, err := options(Setup{Seed: seed, Lab: true, Break: rule})
	if err != nil {
		return LabResult{}, err
	}
	o.Observe = false
	w, r := sim.Run(o, LabSeconds*sim.Second)
	return LabResult{
		Seed: seed, Passed: r.Passed(), Crashes: r.Stats.Crashes, Partitions: r.Stats.Partitions,
		Elections: r.Stats.Elections, Verdict: newVerdict(w.History(), r.Verdict, r.Broken),
	}, nil
}
