// Package check decides whether a recorded history of client operations is
// linearizable: whether every answer could have come from a single, never
// failing server. The search itself is done by Porcupine.
package check

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/anishathalye/porcupine"

	"github.com/navignareddy/anvil/internal/kv"
)

// Outcome of an operation as the client saw it.
type Outcome uint8

// Outcomes. A pending or unknown write may take effect at any later time.
const (
	Pending Outcome = iota
	OK
	Unknown
)

// Op is one client operation with its call and return times.
type Op struct {
	Client  int
	Cmd     kv.Command
	Call    int64
	Return  int64
	Outcome Outcome
	Result  kv.Result
}

func (o Op) finished() bool { return o.Outcome == OK }

type output struct {
	known bool
	res   kv.Result
}

type value struct {
	v  string
	ok bool
}

var model = porcupine.Model{
	Partition: func(h []porcupine.Operation) [][]porcupine.Operation {
		index := map[string]int{}
		var parts [][]porcupine.Operation
		for _, op := range h {
			k := op.Input.(kv.Command).Key
			i, ok := index[k]
			if !ok {
				i = len(parts)
				index[k] = i
				parts = append(parts, nil)
			}
			parts[i] = append(parts[i], op)
		}
		return parts
	},
	Init: func() any { return value{} },
	Step: func(state, in, out any) (bool, any) {
		s, c, o := state.(value), in.(kv.Command), out.(output)
		switch c.Op {
		case kv.Get:
			return o.res.OK == s.ok && o.res.Value == s.v, s
		case kv.Put:
			return true, value{c.Value, true}
		case kv.Delete:
			return !o.known || o.res.OK == s.ok, value{}
		case kv.CAS:
			swap := s.ok && s.v == c.Expect
			if o.known && (o.res.OK != swap || (!swap && o.res.Value != s.v)) {
				return false, s
			}
			if swap {
				return true, value{c.Value, true}
			}
			return true, s
		}
		return false, s
	},
	Equal: func(a, b any) bool { return a == b },
}

func convert(h []Op) []porcupine.Operation {
	ops := make([]porcupine.Operation, 0, len(h))
	for _, o := range h {
		if o.finished() {
			ops = append(ops, porcupine.Operation{ClientId: o.Client, Input: o.Cmd, Call: o.Call, Output: output{true, o.Result}, Return: o.Return})
		} else if o.Cmd.Op != kv.Get { // an unanswered read tells us nothing
			ops = append(ops, porcupine.Operation{ClientId: o.Client, Input: o.Cmd, Call: o.Call, Output: output{}, Return: math.MaxInt64})
		}
	}
	return ops
}

// Verdict is the result of checking a history.
type Verdict struct {
	Linearizable bool
	TimedOut     bool // undecided; never counted as a pass
	Violation    *Violation
}

// Violation points at the first answer no correct store could have given.
type Violation struct {
	Key     string
	Culprit Op
	Context []Op     // earlier operations on the same key, oldest first
	Allowed []string // for reads: the answers that would have been correct
}

// History checks h. A timeout of zero means no limit.
func History(h []Op, timeout time.Duration) Verdict {
	switch porcupine.CheckOperationsTimeout(model, convert(h), timeout) {
	case porcupine.Ok:
		return Verdict{Linearizable: true}
	case porcupine.Unknown:
		return Verdict{TimedOut: true}
	}
	return Verdict{Violation: explain(h)}
}

// until returns the history as it was known at time t.
func until(h []Op, t int64) []Op {
	var out []Op
	for _, o := range h {
		if o.Call > t {
			continue
		}
		if o.finished() && o.Return > t {
			o.Outcome = Pending
		}
		out = append(out, o)
	}
	return out
}

func explain(h []Op) *Violation {
	byKey := map[string][]Op{}
	var keys []string
	for _, o := range h {
		if _, ok := byKey[o.Cmd.Key]; !ok {
			keys = append(keys, o.Cmd.Key)
		}
		byKey[o.Cmd.Key] = append(byKey[o.Cmd.Key], o)
	}
	var best *Violation
	for _, k := range keys {
		ops := byKey[k]
		if legal(ops) {
			continue
		}
		// Once a history is illegal, more operations cannot repair it, so the
		// first illegal moment can be found by binary search.
		var times []int64
		for _, o := range ops {
			if o.finished() {
				times = append(times, o.Return)
			}
		}
		slices.Sort(times)
		at, _ := slices.BinarySearchFunc(times, true, func(t int64, _ bool) int {
			if legal(until(ops, t)) {
				return -1
			}
			return 0
		})
		t := times[at]
		if best != nil && best.Culprit.Return <= t {
			continue
		}
		v := &Violation{Key: k}
		prefix := until(ops, t)
		at = slices.IndexFunc(prefix, func(o Op) bool { return o.finished() && o.Return == t })
		v.Culprit = prefix[at]
		for _, o := range prefix {
			if o != v.Culprit && (o.finished() || o.Cmd.Op != kv.Get) {
				v.Context = append(v.Context, o)
			}
		}
		if v.Culprit.Cmd.Op == kv.Get {
			v.Allowed = allowed(prefix, at)
		}
		best = v
	}
	return best
}

func legal(h []Op) bool { return porcupine.CheckOperations(model, convert(h)) }

// allowed tries every value ever written as the culprit's answer.
func allowed(h []Op, at int) []string {
	h = slices.Clone(h)
	seen := map[string]bool{}
	var out []string
	try := func(name string, r kv.Result) {
		if seen[name] {
			return
		}
		seen[name] = true
		h[at].Result = r
		if legal(h) {
			out = append(out, name)
		}
	}
	try("(nothing)", kv.Result{})
	for _, o := range h {
		if o.Cmd.Op == kv.Put || o.Cmd.Op == kv.CAS {
			try(o.Cmd.Value, kv.Result{OK: true, Value: o.Cmd.Value})
		}
	}
	return out
}

// Describe renders an operation for people.
func Describe(o Op) string {
	c := o.Cmd
	val := func(r kv.Result) string {
		if !r.OK {
			return "nothing"
		}
		return fmt.Sprintf("%q", r.Value)
	}
	switch c.Op {
	case kv.Get:
		return fmt.Sprintf("read %s and got %s", c.Key, val(o.Result))
	case kv.Put:
		return fmt.Sprintf("wrote %s = %q", c.Key, c.Value)
	case kv.Delete:
		return fmt.Sprintf("deleted %s", c.Key)
	}
	verb := "changed"
	if o.finished() && !o.Result.OK {
		verb = "tried to change"
	}
	return fmt.Sprintf("%s %s from %q to %q", verb, c.Key, c.Expect, c.Value)
}

// Counts summarises a history.
func Counts(h []Op) (confirmed, unknown int) {
	for _, o := range h {
		switch o.Outcome {
		case OK:
			confirmed++
		case Unknown:
			unknown++
		}
	}
	return confirmed, unknown
}
