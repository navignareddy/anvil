// Package client talks to an Anvil cluster. It finds the leader, retries
// safely, and tells the caller plainly when a write's outcome is unknown.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Errors returned by Session methods.
var (
	// ErrUnknown means a write may or may not have happened, or a read could
	// not be answered, before the context ended.
	ErrUnknown = errors.New("anvil: outcome unknown")
	// ErrSessionExpired means the cluster forgot this session. Open a new one.
	ErrSessionExpired = errors.New("anvil: session expired")
)

// Client holds the server list. It is safe for concurrent use.
type Client struct {
	servers []string
	leader  atomic.Int32 // index into servers
	http    *http.Client
}

// New creates a client. servers[i] must be the base URL of server i+1.
func New(servers []string) *Client {
	return &Client{servers: servers, http: &http.Client{
		Timeout:   4 * time.Second,
		Transport: &http.Transport{MaxIdleConnsPerHost: 1024, Proxy: nil},
	}}
}

// Session is one logical client. Its operations run one at a time, which is
// what lets the cluster recognise retries by number.
type Session struct {
	c   *Client
	id  uint64
	mu  sync.Mutex
	seq uint64
}

// Session opens a session with a random identity.
func (c *Client) Session() *Session {
	return &Session{c: c, id: rand.Uint64() | 1}
}

// Resume opens a session with a known identity, so that a caller that has its
// own request IDs, such as the gateway, can pass them on.
func (c *Client) Resume(id, seq uint64) *Session { return &Session{c: c, id: id, seq: seq - 1} }

type body struct {
	Value   *string `json:"value"`
	Found   *bool   `json:"found"`
	Swapped *bool   `json:"swapped"`
	Error   string  `json:"error"`
	Leader  int     `json:"leader"`
}

// Get reads a key.
func (s *Session) Get(ctx context.Context, key string) (value string, found bool, err error) {
	b, err := s.c.do(ctx, "GET", "/kv/", key, nil, nil)
	if err != nil || b.Value == nil {
		return "", false, err
	}
	return *b.Value, true, nil
}

// Put writes a key.
func (s *Session) Put(ctx context.Context, key, value string) error {
	_, err := s.write(ctx, "PUT", "/kv/", key, []byte(value))
	return err
}

// Delete removes a key and reports whether it existed.
func (s *Session) Delete(ctx context.Context, key string) (bool, error) {
	b, err := s.write(ctx, "DELETE", "/kv/", key, nil)
	return b.Found != nil && *b.Found, err
}

// CompareAndSwap writes value only if the key currently holds expect. When it
// does not, the current value is returned.
func (s *Session) CompareAndSwap(ctx context.Context, key, expect, value string) (swapped bool, current string, err error) {
	in, _ := json.Marshal(map[string]string{"expect": expect, "value": value})
	b, err := s.write(ctx, "POST", "/cas/", key, in)
	if b.Value != nil {
		current = *b.Value
	}
	return b.Swapped != nil && *b.Swapped, current, err
}

func (s *Session) write(ctx context.Context, method, path, key string, data []byte) (body, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return s.c.do(ctx, method, path, key, data, http.Header{
		"Anvil-Client": {strconv.FormatUint(s.id, 10)},
		"Anvil-Seq":    {strconv.FormatUint(s.seq, 10)},
	})
}

// do repeats one request, with one request ID, until it is settled.
func (c *Client) do(ctx context.Context, method, path, key string, data []byte, h http.Header) (body, error) {
	target := int(c.leader.Load())
	escaped := strings.ReplaceAll(url.PathEscape(key), "%2F", "/")
	for {
		if ctx.Err() != nil {
			return body{}, fmt.Errorf("%w: %w", ErrUnknown, ctx.Err())
		}
		b, code, err := c.once(ctx, method, c.servers[target]+path+escaped, data, h)
		switch {
		case err != nil || code == http.StatusGatewayTimeout || code >= 500:
			target = (target + 1) % len(c.servers)
		case code == http.StatusMisdirectedRequest:
			if l := b.Leader; l >= 1 && l <= len(c.servers) && l-1 != target {
				target = l - 1
				continue // the hint is usually right, so do not wait
			}
			target = (target + 1) % len(c.servers)
		case code == http.StatusGone:
			return b, ErrSessionExpired
		case code == http.StatusBadRequest:
			return b, errors.New("anvil: " + b.Error)
		default:
			c.leader.Store(int32(target))
			return b, nil
		}
		select {
		case <-time.After(time.Duration(5+rand.IntN(20)) * time.Millisecond):
		case <-ctx.Done():
		}
	}
}

func (c *Client) once(ctx context.Context, method, u string, data []byte, h http.Header) (b body, code int, err error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(data))
	if err != nil {
		return b, 0, err
	}
	for k, v := range h {
		req.Header[k] = v
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return b, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err == nil {
		err = json.Unmarshal(raw, &b)
	}
	return b, resp.StatusCode, err
}
