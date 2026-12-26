package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"time"

	"xtuiconsole/internal/api"
)

// Endpoint is the address of a named pipe or Unix socket.
type Endpoint struct {
	Path string
	// System endpoints accept only administrators; others only their owner.
	System bool
}

// Client talks to a service.
type Client struct {
	Endpoint Endpoint
	http     *http.Client
}

var (
	// ErrNotRunning means nobody is listening on the endpoint.
	ErrNotRunning = errors.New("the service is not running")
	// ErrDenied means the service runs but this user may not control it.
	ErrDenied = errors.New("access to the service denied")
)

// Dial connects to a service and verifies that it answers.
func Dial(ctx context.Context, ep Endpoint) (*Client, api.Status, error) {
	c := &Client{Endpoint: ep, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, ep.Path) },
	}}}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := Call(ctx, c, api.StatusGet, api.Empty{})
	if err != nil {
		return nil, st, err
	}
	if st.Protocol != api.Protocol {
		return nil, st, fmt.Errorf("the service is version %s and speaks a different protocol than this program (%s); update the installed service", st.Version, api.Version)
	}
	return c, st, nil
}

// Call invokes a method.
func Call[Q, R any](ctx context.Context, c *Client, m api.Method[Q, R], q Q) (R, error) {
	var res R
	body, err := json.Marshal(q)
	if err != nil {
		return res, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://xtui/"+string(m), bytes.NewReader(body))
	if err != nil {
		return res, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrPermission):
			return res, ErrDenied
		case notListening(err):
			return res, ErrNotRunning
		}
		return res, fmt.Errorf("cannot reach the service: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return res, json.NewDecoder(resp.Body).Decode(&res)
	}
	e := &api.Error{}
	if json.NewDecoder(resp.Body).Decode(e) != nil || e.Code == "" {
		return res, fmt.Errorf("the service answered %s", resp.Status)
	}
	return res, e
}
