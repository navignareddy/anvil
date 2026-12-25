// Package check decides whether a recorded history of client operations is
// linearizable: whether every answer could have come from a single, never
// failing server. The search itself is done by Porcupine.
package check

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"sort"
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

// judge checks operations on a single key. It gives up after limit, which must
// be positive: Porcupine takes zero to mean "never", and a hard history can
// then use up all memory.
func judge(ops []Op, limit time.Duration) porcupine.CheckResult {
	limit = max(limit, time.Millisecond)
	steps := 0
	return porcupine.CheckOperationsTimeout(porcupine.Model{
		Init: func() any { return value{} },
		Step: func(state, in, out any) (bool, any) {
			// WebAssembly has one thread. Without a pause the timeout could
			// never fire there.
			if steps++; steps%4096 == 0 {
				runtime.Gosched()
			}
			return step(state.(value), in.(kv.Command), out.(output))
		},
		Equal: func(a, b any) bool { return a == b },
	}, convert(ops), limit)
}

// step is the specification: what a single correct server would answer.
func step(s value, c kv.Command, o output) (bool, value) {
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

const (
	quick = 100 * time.Millisecond
	cuts  = 24
)

// History checks h, one key at a time. Undecided keys make the verdict
// TimedOut, unless another key is provably wrong. limit bounds the final
// attempt at each hard key.
func History(h []Op, limit time.Duration) Verdict {
	byKey := map[string][]Op{}
	var keys []string
	for _, o := range h {
		if _, ok := byKey[o.Cmd.Key]; !ok {
			keys = append(keys, o.Cmd.Key)
		}
		byKey[o.Cmd.Key] = append(byKey[o.Cmd.Key], o)
	}
	out := Verdict{Linearizable: true}
	for _, k := range keys {
		ops := byKey[k]
		if out.Violation != nil {
			limit = quick // already condemned; do not work hard on the rest
		}
		switch result, times := judgeKey(ops, limit); result {
		case porcupine.Unknown:
			out.Linearizable, out.TimedOut = false, true
		case porcupine.Illegal:
			v := explain(k, ops, times)
			if out.Violation == nil || v.Culprit.Return < out.Violation.Culprit.Return {
				out.Violation = v
			}
		}
	}
	if out.Violation != nil {
		out.Linearizable, out.TimedOut = false, false
	}
	return out
}

// judgeKey decides one key. If it is illegal, times holds the moments at
// which answers arrived, up to one by which the history was already illegal.
func judgeKey(ops []Op, limit time.Duration) (result porcupine.CheckResult, times []int64) {
	for _, o := range ops {
		if o.finished() {
			times = append(times, o.Return)
		}
	}
	slices.Sort(times)
	if result = judge(ops, quick); result != porcupine.Unknown {
		return result, times
	}
	// Disproving a long history can take exponential time and memory, because
	// everything after the mistake multiplies the possibilities. A prefix that
	// ends soon after the mistake is cheap, and an illegal prefix condemns the
	// whole history.
	for i := 1; i < cuts; i++ {
		n := len(times) * i / cuts
		if n > 0 && judge(until(ops, times[n-1]), quick) == porcupine.Illegal {
			return porcupine.Illegal, times[:n]
		}
	}
	return judge(ops, limit), times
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

// explain finds the first illegal answer by binary search: once a history is
// illegal, more operations cannot repair it.
func explain(key string, ops []Op, times []int64) *Violation {
	at := sort.Search(len(times)-1, func(i int) bool {
		return judge(until(ops, times[i]), quick) == porcupine.Illegal
	})
	t := times[at]
	prefix := until(ops, t)
	at = slices.IndexFunc(prefix, func(o Op) bool { return o.finished() && o.Return == t })
	v := &Violation{Key: key, Culprit: prefix[at]}
	for i, o := range prefix {
		if i != at && (o.finished() || o.Cmd.Op != kv.Get) {
			v.Context = append(v.Context, o)
		}
	}
	if v.Culprit.Cmd.Op == kv.Get {
		v.Allowed = allowed(prefix, at)
	}
	return v
}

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
		if judge(h, quick) == porcupine.Ok {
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
