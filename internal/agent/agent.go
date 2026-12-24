// Package agent supervises one Anvil server as a child process so that it can
// be killed and restarted on request. The kill is SIGKILL: the server gets no
// chance to clean up.
package agent

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Agent owns one child process.
type Agent struct {
	Args []string // arguments for this same executable
	Log  *slog.Logger
	Out  *os.File

	mu     sync.Mutex
	cmd    *exec.Cmd
	exited chan struct{}
	wanted bool
}

// Start launches the server if it is not running.
func (a *Agent) Start() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wanted = true
	return a.start()
}

func (a *Agent) start() error {
	if a.running() {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, a.Args...)
	cmd.Stdout, cmd.Stderr = a.Out, a.Out
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	a.cmd, a.exited = cmd, exited
	go func() {
		err := cmd.Wait()
		close(exited)
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.wanted && a.cmd == cmd { // it stopped by itself
			a.Log.Error("server exited", "args", a.Args, "err", err)
			time.AfterFunc(time.Second, func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				if a.wanted {
					a.start()
				}
			})
		}
	}()
	return nil
}

func (a *Agent) running() bool {
	if a.cmd == nil {
		return false
	}
	select {
	case <-a.exited:
		return false
	default:
		return true
	}
}

// Kill sends SIGKILL and waits until the process is gone.
func (a *Agent) Kill() {
	a.mu.Lock()
	a.wanted = false
	if !a.running() {
		a.mu.Unlock()
		return
	}
	a.cmd.Process.Kill()
	exited := a.exited
	a.mu.Unlock()
	<-exited
}

// Handler exposes the agent over HTTP.
func (a *Agent) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /start", func(w http.ResponseWriter, _ *http.Request) {
		if err := a.Start(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("POST /kill", func(http.ResponseWriter, *http.Request) { a.Kill() })
	return mux
}

// Serve starts the server and answers control requests until ctx ends.
func (a *Agent) Serve(ctx context.Context, l net.Listener) error {
	if err := a.Start(); err != nil {
		return err
	}
	defer a.Kill()
	srv := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { srv.Close() })
	defer stop()
	err := srv.Serve(l)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
