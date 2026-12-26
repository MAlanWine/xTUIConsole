package engine

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/xconf"
)

func (g *group) describe() api.Group {
	return api.Group{ID: g.ID, Name: g.Name, URL: g.URL, UpdatedAt: g.UpdatedAt, LastError: g.LastError, Count: len(g.Nodes)}
}

func (e *Engine) group(id string) (*group, error) {
	for _, g := range e.st.Groups {
		if g.ID == id {
			return g, nil
		}
	}
	return nil, fail(api.ErrNotFound, "no such group: %s", id)
}

// writable returns a group whose nodes may be edited.
func (e *Engine) writable(id string) (*group, error) {
	g, err := e.group(id)
	if err == nil && g.URL != "" {
		return nil, fail(api.ErrReadOnly, "%q is a subscription; its nodes are read-only", g.Name)
	}
	return g, err
}

func (e *Engine) ListGroups(context.Context, api.Empty) ([]api.Group, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []api.Group{}
	for _, g := range e.st.Groups {
		out = append(out, g.describe())
	}
	return out, nil
}

// SaveGroup creates a group (empty ID) or changes its name and URL. Whether a
// group is a subscription is fixed at creation: turning one into the other
// would silently make hand-made nodes disposable.
func (e *Engine) SaveGroup(_ context.Context, r api.Group) (api.Group, error) {
	r.Name, r.URL = strings.TrimSpace(r.Name), strings.TrimSpace(r.URL)
	if r.Name == "" {
		return r, fail(api.ErrBadRequest, "the name must not be empty")
	}
	if r.URL != "" {
		if u, err := url.Parse(r.URL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return r, fail(api.ErrBadRequest, "the subscription must be an http(s) URL")
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, g := range e.st.Groups {
		if g.ID != r.ID && g.Name == r.Name {
			return r, fail(api.ErrBadRequest, "a group named %q already exists", r.Name)
		}
	}
	if r.ID == "" {
		g := &group{ID: newID(), Name: r.Name, URL: r.URL, Nodes: []api.Node{}}
		e.st.Groups = append(e.st.Groups, g)
		return g.describe(), e.commit()
	}
	g, err := e.group(r.ID)
	if err != nil {
		return r, err
	}
	if (g.URL == "") != (r.URL == "") {
		return r, fail(api.ErrBadRequest, "a group cannot be converted to or from a subscription")
	}
	g.Name, g.URL = r.Name, r.URL
	return g.describe(), e.commit()
}

func (e *Engine) DeleteGroup(_ context.Context, r api.ID) (api.Empty, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.group(r.ID); err != nil {
		return api.Empty{}, err
	}
	e.st.Groups = slices.DeleteFunc(e.st.Groups, func(g *group) bool { return g.ID == r.ID })
	return api.Empty{}, e.commit()
}

func (e *Engine) ListNodes(_ context.Context, r api.ID) ([]api.Node, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g, err := e.group(r.ID)
	if err != nil {
		return nil, err
	}
	return slices.Clone(g.Nodes), nil
}

func makeNodes(groupID string, in []xconf.Node) []api.Node {
	out := make([]api.Node, 0, len(in))
	for _, n := range in {
		out = append(out, api.Node{ID: newID(), GroupID: groupID, Name: n.Name, Outbound: n.Outbound})
	}
	return out
}

func (e *Engine) AddNodes(_ context.Context, r api.AddNodes) (api.AddNodesResult, error) {
	res := api.AddNodesResult{Added: []api.Node{}}
	parsed, errs := xconf.ParseLinks(r.Text)
	for _, err := range errs {
		res.Errors = append(res.Errors, err.Error())
	}
	for _, n := range r.Nodes {
		out, err := nodeOutbound(n.Outbound)
		if err != nil {
			return res, err
		}
		parsed = append(parsed, xconf.Node{Name: n.Name, Outbound: out})
	}
	if len(parsed) == 0 {
		msg := "no nodes found in the input"
		if len(res.Errors) > 0 {
			msg = strings.Join(res.Errors, "\n")
		}
		return res, fail(api.ErrBadRequest, "%s", msg)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	g, err := e.writable(r.GroupID)
	if err != nil {
		return res, err
	}
	res.Added = makeNodes(g.ID, parsed)
	g.Nodes = append(g.Nodes, res.Added...)
	return res, e.commit()
}

func nodeOutbound(raw []byte) ([]byte, error) {
	out, err := xconf.ParseObject(raw)
	if err != nil {
		return nil, fail(api.ErrInvalid, "invalid JSON: %v", err)
	}
	if !xconf.IsProxy(xconf.Get(out, "protocol").String()) {
		return nil, fail(api.ErrInvalid, "a node must be an outbound with a proxy protocol")
	}
	return xconf.CleanNode(xconf.NormalizeOutbound(out)), nil
}

func (e *Engine) UpdateNode(_ context.Context, n api.Node) (api.Empty, error) {
	out, err := nodeOutbound(n.Outbound)
	if err != nil {
		return api.Empty{}, err
	}
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" {
		return api.Empty{}, fail(api.ErrBadRequest, "the name must not be empty")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	g, err := e.writable(n.GroupID)
	if err != nil {
		return api.Empty{}, err
	}
	for i := range g.Nodes {
		if g.Nodes[i].ID == n.ID {
			g.Nodes[i].Name, g.Nodes[i].Outbound = n.Name, out
			return api.Empty{}, e.commit()
		}
	}
	return api.Empty{}, fail(api.ErrNotFound, "no such node: %s", n.ID)
}

func (e *Engine) DeleteNodes(_ context.Context, r api.NodeRef) (api.Empty, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g, err := e.writable(r.GroupID)
	if err != nil {
		return api.Empty{}, err
	}
	before := len(g.Nodes)
	g.Nodes = slices.DeleteFunc(g.Nodes, func(n api.Node) bool { return slices.Contains(r.IDs, n.ID) })
	if len(g.Nodes) == before {
		return api.Empty{}, fail(api.ErrNotFound, "no such node")
	}
	return api.Empty{}, e.commit()
}

const maxSubscription = 16 << 20

func fetchSubscription(ctx context.Context, link string) ([]xconf.Node, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "xtui/"+api.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ue, ok := err.(*url.Error); ok { // do not repeat the secret URL
			err = ue.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fail(api.ErrSubscription, "server answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscription+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSubscription {
		return nil, fail(api.ErrSubscription, "the response is too large")
	}
	nodes, errs := xconf.ParseLinks(string(body))
	if len(nodes) == 0 {
		if len(errs) > 0 {
			return nil, errs[0]
		}
		return nil, fail(api.ErrSubscription, "the subscription contains no nodes")
	}
	return nodes, nil
}

// RefreshGroup downloads a subscription. On failure the old nodes are kept.
func (e *Engine) RefreshGroup(ctx context.Context, r api.ID) (api.Group, error) {
	e.mu.Lock()
	g, err := e.group(r.ID)
	if err != nil {
		e.mu.Unlock()
		return api.Group{}, err
	}
	link, name := g.URL, g.Name
	e.mu.Unlock()
	if link == "" {
		return api.Group{}, fail(api.ErrBadRequest, "%q is not a subscription", name)
	}
	nodes, ferr := fetchSubscription(ctx, link)

	e.mu.Lock()
	defer e.mu.Unlock()
	if g, err = e.group(r.ID); err != nil {
		return api.Group{}, err
	}
	if ferr != nil {
		g.LastError = ferr.Error()
		_ = e.commit()
		return g.describe(), fail(api.ErrSubscription, "%v", ferr)
	}
	g.Nodes, g.UpdatedAt, g.LastError = makeNodes(g.ID, nodes), time.Now(), ""
	return g.describe(), e.commit()
}

func (e *Engine) subscriptionLoop() {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	tried := map[string]time.Time{}
	for {
		select {
		case <-e.quit:
			return
		case <-tick.C:
		}
		hours := e.settings().SubHours
		if hours <= 0 {
			continue
		}
		every := time.Duration(hours) * time.Hour
		groups, _ := e.ListGroups(context.Background(), api.Empty{})
		for _, g := range groups {
			if g.URL == "" || time.Since(g.UpdatedAt) < every || time.Since(tried[g.ID]) < 10*time.Minute {
				continue
			}
			tried[g.ID] = time.Now()
			_, _ = e.RefreshGroup(context.Background(), api.ID{ID: g.ID})
		}
	}
}
