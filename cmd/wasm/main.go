//go:build js && wasm

// Command wasm exposes a private cluster and the safety lab to the console. It
// runs inside a Web Worker, so every visitor has their own cluster and the
// site needs no server.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/navignareddy/anvil/internal/session"
	"github.com/navignareddy/anvil/internal/sim"
)

var current *session.Session

type reply struct {
	OK    any    `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

// expose registers a function that takes and returns JSON strings.
func expose[T any](api js.Value, name string, f func(T) (any, error)) {
	api.Set(name, js.FuncOf(func(_ js.Value, args []js.Value) any {
		var in T
		var out reply
		err := json.Unmarshal([]byte(args[0].String()), &in)
		if err == nil {
			out.OK, err = f(in)
		}
		if err != nil {
			out = reply{Error: err.Error()}
		}
		b, _ := json.Marshal(out)
		return string(b)
	}))
}

func main() {
	api := js.Global().Get("Object").New()
	expose(api, "load", func(r session.Recording) (any, error) {
		s, err := session.Load(r)
		if err == nil {
			current = s
		}
		return true, err
	})
	expose(api, "act", func(a session.Action) (any, error) { return true, current.Act(a) })
	expose(api, "frame", func(in struct {
		To        sim.Time `json:"to"`
		StoryFrom int      `json:"storyFrom"`
		Tail      int      `json:"tail"`
	}) (any, error) {
		return current.Frame(in.To, in.StoryFrom, in.Tail), nil
	})
	expose(api, "rewind", func(t sim.Time) (any, error) {
		s, err := current.Rewind(t)
		if err == nil {
			current = s
		}
		return true, err
	})
	expose(api, "recording", func(struct{}) (any, error) { return current.Recording(), nil })
	expose(api, "check", func(struct{}) (any, error) { return current.Check(), nil })
	expose(api, "lab", func(in struct {
		Seed  uint64 `json:"seed"`
		Break string `json:"break"`
	}) (any, error) {
		return session.Lab(in.Seed, in.Break)
	})
	js.Global().Set("anvil", api)
	js.Global().Call("anvilReady")
	select {}
}
