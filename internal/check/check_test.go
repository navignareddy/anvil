package check

import (
	"reflect"
	"testing"
	"time"

	"github.com/navignareddy/anvil/internal/kv"
)

func op(client int, call, ret int64, c kv.Command, r kv.Result) Op {
	return Op{Client: client, Cmd: c, Call: call, Return: ret, Outcome: OK, Result: r}
}

func TestStaleReadIsExplained(t *testing.T) {
	put := func(v string) kv.Command { return kv.Command{Op: kv.Put, Key: "k", Value: v} }
	get := kv.Command{Op: kv.Get, Key: "k"}
	h := []Op{
		op(1, 0, 10, put("a"), kv.Result{OK: true}),
		op(1, 20, 30, put("b"), kv.Result{OK: true}),
		op(2, 40, 50, get, kv.Result{OK: true, Value: "a"}),
		op(3, 60, 70, get, kv.Result{OK: true, Value: "b"}),
	}
	v := History(h, time.Second)
	if v.Linearizable || v.Violation == nil {
		t.Fatal("stale read accepted")
	}
	if v.Violation.Culprit != h[2] || !reflect.DeepEqual(v.Violation.Allowed, []string{"b"}) {
		t.Fatalf("got %+v", v.Violation)
	}
	h[2].Result.Value = "b"
	if !History(h, time.Second).Linearizable {
		t.Fatal("correct history rejected")
	}
}

func TestUnknownWriteMayLandLater(t *testing.T) {
	h := []Op{
		{Client: 1, Cmd: kv.Command{Op: kv.Put, Key: "k", Value: "x"}, Call: 0, Return: 5, Outcome: Unknown},
		op(2, 10, 20, kv.Command{Op: kv.Get, Key: "k"}, kv.Result{}),
		op(2, 30, 40, kv.Command{Op: kv.Get, Key: "k"}, kv.Result{OK: true, Value: "x"}),
	}
	if !History(h, time.Second).Linearizable {
		t.Fatal("an unknown write may take effect after its client gave up")
	}
	h[1].Result, h[2].Result = h[2].Result, h[1].Result
	if History(h, time.Second).Linearizable {
		t.Fatal("a write must not disappear once seen")
	}
}
