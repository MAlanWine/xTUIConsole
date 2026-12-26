package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/engine"
	"xtuiconsole/internal/xconf"
)

const uid = "5783a3e7-e373-51cd-8642-c83782b807c5"

type rig struct {
	*testing.T
	c   *Client
	ctx context.Context
}

func newRig(t *testing.T, xray string) *rig {
	dir := t.TempDir()
	ep := Endpoint{Path: filepath.Join(dir, "s", "x.sock")}
	if runtime.GOOS == "windows" {
		ep.Path = fmt.Sprintf(`\\.\pipe\xtui-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	}
	if _, _, err := Dial(t.Context(), ep); err != ErrNotRunning {
		t.Fatalf("dial before listen: %v", err)
	}
	e, err := engine.New(dir, "direct")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Listen(ep)
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(e)
	e.Run()
	t.Cleanup(func() { s.Close(); e.Close() })
	if _, err := Listen(ep); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("second listener: %v", err)
	}
	c, st, err := Dial(t.Context(), ep)
	if err != nil || st.Mode != "direct" {
		t.Fatal(st, err)
	}
	r := &rig{t, c, t.Context()}
	if xray != "" {
		must(r, api.SettingsSet, api.Settings{XrayPath: xray, IPv4: "127.0.0.1", IPv6: "::1"})
	}
	return r
}

func must[Q, R any](r *rig, m api.Method[Q, R], q Q) R {
	r.Helper()
	res, err := Call(r.ctx, r.c, m, q)
	if err != nil {
		r.Fatalf("%s: %v", string(m), err)
	}
	return res
}

func wantCode[Q, R any](r *rig, code string, m api.Method[Q, R], q Q) {
	r.Helper()
	_, err := Call(r.ctx, r.c, m, q)
	if e, ok := err.(*api.Error); !ok || e.Code != code {
		r.Errorf("%s: want %s, got %v", string(m), code, err)
	}
}

func port(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// fetch requests target through a local socks proxy.
func fetch(socks int, target string) error {
	tr := &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: fmt.Sprintf("127.0.0.1:%d", socks)})}
	resp, err := (&http.Client{Transport: tr, Timeout: 4 * time.Second}).Get(target)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "hello" {
		return fmt.Errorf("got %q", b)
	}
	return nil
}

func (r *rig) update(id string, cfg []byte, mode, want string) api.UpdateResult {
	r.Helper()
	res := must(r, api.ProfileUpdate, api.UpdateProfile{ID: id, Config: cfg, Mode: mode})
	if res.Result != want {
		r.Fatalf("update: want %s, got %+v", want, res)
	}
	return res
}

func (r *rig) get(id string) api.Profile { r.Helper(); return must(r, api.ProfileGet, api.ID{ID: id}) }

func TestEndToEnd(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("XTUI_TEST_XRAY"))
	if len(bins) == 0 {
		t.Skip("XTUI_TEST_XRAY not set")
	}
	for _, b := range bins {
		t.Run(filepath.Base(b), func(t *testing.T) { endToEnd(t, b) })
	}
}

func endToEnd(t *testing.T, bin string) {
	r := newRig(t, bin)
	if st := must(r, api.StatusGet, api.Empty{}); st.XrayVer == "" || st.XrayError != "" {
		t.Fatalf("status %+v", st)
	}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") }))
	defer web.Close()

	// Server with two VLESS inbounds.
	p1, p2, socks := port(t), port(t), port(t)
	vlessIn := func(tag string, port int) []byte {
		return []byte(fmt.Sprintf(`{"tag":%q,"listen":"127.0.0.1","port":%d,"protocol":"vless","settings":{"clients":[{"id":%q,"email":"u@x"}],"decryption":"none"}}`, tag, port, uid))
	}
	srvCfg := xconf.NewProfile("server")
	// Recent xray versions refuse to proxy to private addresses by default.
	srvCfg = xconf.Set(srvCfg, "outbounds.0.settings.firewall", []xconf.Obj{xconf.Obj{}.Set("action", "allow")})
	srvCfg, _ = xconf.AddInbound(srvCfg, vlessIn("in1", p1), "in1")
	srv := must(r, api.ProfileCreate, api.CreateProfile{Name: "srv", Config: srvCfg})
	must(r, api.ProfileStart, api.ID{ID: srv.ID})

	// The client is built from the server's own share link.
	links := must(r, api.ProfileLinks, api.ID{ID: srv.ID})
	if len(links.Inbounds) != 1 || len(links.Inbounds[0].Users) != 1 || links.Inbounds[0].Users[0].V6 == "" || !links.Inbounds[0].Local {
		t.Fatalf("links %+v", links)
	}
	node, err := xconf.ParseLink(links.Inbounds[0].Users[0].V4)
	if err != nil || !strings.HasSuffix(node.Name, "u@x") {
		t.Fatal(node.Name, err)
	}
	cliCfg, _, _ := xconf.AddOutbound(xconf.NewProfile("client"), node.Outbound, "A")
	cliCfg = xconf.Set(cliCfg, "inbounds.0.port", socks)
	cli := must(r, api.ProfileCreate, api.CreateProfile{Name: "cli", Config: cliCfg})
	must(r, api.ProfileStart, api.ID{ID: cli.ID})
	pid := r.get(cli.ID).PID
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("plain proxy: %v", err)
	}
	samePID := func(what string) {
		t.Helper()
		if p := r.get(cli.ID); p.PID != pid || p.State != api.Running || p.Pending {
			t.Fatalf("%s: process changed or pending: %+v", what, p)
		}
	}

	// Hot: open a second server inbound, then chain A through B on the client.
	srvCfg2, _ := xconf.AddInbound(srvCfg, vlessIn("in2", p2), "in2")
	r.update(srv.ID, srvCfg2, api.ModeAuto, api.ResultHot)
	chained, _, _ := xconf.AddOutbound(cliCfg, xconf.Set(node.Outbound, "settings.port", p2), "B")
	chained = xconf.Set(chained, "outbounds.0.streamSettings.sockopt.dialerProxy", "B")
	r.update(cli.ID, chained, api.ModeAuto, api.ResultHot)
	samePID("chain")
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("chained proxy: %v", err)
	}
	// Closing in2 must break the chain, proving that traffic really used it.
	r.update(srv.ID, srvCfg, api.ModeAuto, api.ResultHot)
	if err := fetch(socks, web.URL); err == nil {
		t.Fatal("chain works without its second hop")
	}
	r.update(srv.ID, srvCfg2, api.ModeAuto, api.ResultHot)
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("chain after reopening: %v", err)
	}
	loop := xconf.Set(chained, "outbounds.3.streamSettings.sockopt.dialerProxy", "A")
	wantCode(r, api.ErrInvalid, api.ProfileUpdate, api.UpdateProfile{ID: cli.ID, Config: loop, Mode: api.ModeAuto})

	// Hot: routing rules.
	blocked := xconf.Set(chained, "routing.rules", []xconf.Obj{xconf.Obj{}.Set("ip", []string{"127.0.0.1"}).Set("outboundTag", "block")})
	r.update(cli.ID, blocked, api.ModeAuto, api.ResultHot)
	if err := fetch(socks, web.URL); err == nil {
		t.Fatal("blocking rule has no effect")
	}
	r.update(cli.ID, chained, api.ModeAuto, api.ResultHot)
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("after removing the rule: %v", err)
	}
	samePID("rules")

	// Hot: PROXY protocol on the inbound.
	pp := xconf.Set(chained, "inbounds.0.streamSettings.sockopt.acceptProxyProtocol", true)
	r.update(cli.ID, pp, api.ModeAuto, api.ResultHot)
	if err := fetch(socks, web.URL); err == nil {
		t.Error("connection without PROXY header accepted")
	}
	if err := socksHello(socks, "PROXY TCP4 192.0.2.1 192.0.2.2 1111 2222\r\n"); err != nil {
		t.Errorf("connection with PROXY header: %v", err)
	}
	r.update(cli.ID, chained, api.ModeAuto, api.ResultHot)
	samePID("proxy protocol")

	// Hot failure: occupied port. Nothing may change.
	busy, _ := net.Listen("tcp", "127.0.0.1:0")
	defer busy.Close()
	bp := busy.Addr().(*net.TCPAddr).Port
	clash := xconf.Set(chained, "inbounds.0.port", bp)
	res := r.update(cli.ID, clash, api.ModeAuto, api.ResultNeedsConfirm)
	if len(res.Reasons) != 1 || res.Reasons[0] != api.ReasonHotFailed || res.Detail == "" {
		t.Errorf("hot failure: %+v", res)
	}
	samePID("failed hot update")
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("not restored after failed hot update: %v", err)
	}
	wantCode(r, api.ErrReverted, api.ProfileUpdate, api.UpdateProfile{ID: cli.ID, Config: clash, Mode: api.ModeRestart})
	if err := fetch(socks, web.URL); err != nil {
		t.Fatalf("not reverted after failed restart: %v", err)
	}
	pid = r.get(cli.ID).PID

	// Restart-only change: confirm, later, restart.
	logCfg := xconf.Set(chained, "log.loglevel", "info")
	if res := r.update(cli.ID, logCfg, api.ModeCheck, api.ResultNeedsConfirm); strings.Join(res.Reasons, ",") != "log" {
		t.Errorf("reasons %v", res.Reasons)
	}
	rev := r.get(cli.ID).Rev
	r.update(cli.ID, logCfg, api.ModeAuto, api.ResultNeedsConfirm)
	if r.get(cli.ID).Rev != rev {
		t.Error("needs_confirm must not save")
	}
	r.update(cli.ID, logCfg, api.ModeLater, api.ResultLater)
	if p := r.get(cli.ID); !p.Pending || p.PID != pid {
		t.Errorf("later: %+v", p)
	}
	wantCode(r, api.ErrConflict, api.ProfileUpdate, api.UpdateProfile{ID: cli.ID, Config: logCfg, Mode: api.ModeAuto, BaseRev: rev})
	r.update(cli.ID, logCfg, api.ModeRestart, api.ResultRestarted)
	if p := r.get(cli.ID); p.Pending || p.PID == pid || p.PID == 0 {
		t.Errorf("restart: %+v", p)
	}
	if err := fetch(socks, web.URL); err != nil {
		t.Fatal(err)
	}

	// Crash recovery.
	pid = r.get(cli.ID).PID
	proc, _ := os.FindProcess(pid)
	_ = proc.Kill()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if p := r.get(cli.ID); p.State == api.Running && p.PID != pid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not restarted: %+v", r.get(cli.ID))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := fetch(socks, web.URL); err != nil {
		t.Fatal(err)
	}
	if l := must(r, api.ProfileLogs, api.LogsRequest{ID: cli.ID}); len(l.Lines) == 0 {
		t.Error("no logs")
	}

	// Invalid configs are refused while running and only warned about when stopped.
	broken := xconf.Set(chained, "outbounds.0.protocol", "nope")
	wantCode(r, api.ErrInvalid, api.ProfileUpdate, api.UpdateProfile{ID: cli.ID, Config: broken, Mode: api.ModeAuto})
	must(r, api.ProfileStop, api.ID{ID: cli.ID})
	if res := r.update(cli.ID, broken, api.ModeAuto, api.ResultSaved); len(res.Warnings) == 0 {
		t.Error("no warning")
	}
	wantCode(r, api.ErrStartFailed, api.ProfileStart, api.ID{ID: cli.ID})
	if p := r.get(cli.ID); p.State != api.Failed || p.LastError == "" {
		t.Errorf("%+v", p)
	}
	must(r, api.ProfileDelete, api.ID{ID: srv.ID})
	if err := socksHello(p1, ""); err == nil {
		t.Error("deleted profile still listening")
	}
}

func socksHello(port int, prefix string) error {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	io.WriteString(c, prefix+"\x05\x01\x00")
	b := make([]byte, 2)
	if _, err := io.ReadFull(bufio.NewReader(c), b); err != nil || b[0] != 5 {
		return fmt.Errorf("%v %v", b, err)
	}
	return nil
}

func TestNodesAndSubscriptions(t *testing.T) {
	r := newRig(t, "")
	link := "trojan://pw@example.com:443?security=tls&type=tcp#one"
	body, status := link+"\n"+strings.Replace(link, "#one", "#two", 1), 200
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	defer sub.Close()

	g := must(r, api.GroupSave, api.Group{Name: "mine"})
	added := must(r, api.NodeAdd, api.AddNodes{GroupID: g.ID, Text: link + "\nbad://x"})
	if len(added.Added) != 1 || len(added.Errors) != 1 {
		t.Fatalf("%+v", added)
	}
	n := added.Added[0]
	n.Name = "renamed"
	must(r, api.NodeUpdate, n)
	if l := must(r, api.NodeList, api.ID{ID: g.ID}); l[0].Name != "renamed" {
		t.Error("rename lost")
	}
	must(r, api.NodeDelete, api.NodeRef{GroupID: g.ID, IDs: []string{n.ID}})

	s := must(r, api.GroupSave, api.Group{Name: "sub", URL: sub.URL})
	if s = must(r, api.GroupRefresh, api.ID{ID: s.ID}); s.Count != 2 {
		t.Fatalf("%+v", s)
	}
	nodes := must(r, api.NodeList, api.ID{ID: s.ID})
	wantCode(r, api.ErrReadOnly, api.NodeAdd, api.AddNodes{GroupID: s.ID, Text: link})
	wantCode(r, api.ErrReadOnly, api.NodeUpdate, nodes[0])
	wantCode(r, api.ErrReadOnly, api.NodeDelete, api.NodeRef{GroupID: s.ID, IDs: []string{nodes[0].ID}})
	wantCode(r, api.ErrBadRequest, api.GroupSave, api.Group{ID: s.ID, Name: "sub"})
	status = 500
	wantCode(r, api.ErrSubscription, api.GroupRefresh, api.ID{ID: s.ID})
	if l := must(r, api.NodeList, api.ID{ID: s.ID}); len(l) != 2 {
		t.Error("failed refresh dropped nodes")
	}
	must(r, api.NodeAdd, api.AddNodes{GroupID: g.ID, Nodes: nodes[:1]}) // copying out is fine
	must(r, api.GroupDelete, api.ID{ID: s.ID})
	wantCode(r, api.ErrBadRequest, api.ProfileCreate, api.CreateProfile{Name: "x", Template: "?"})
	wantCode(r, api.ErrInvalid, api.ProfileCreate, api.CreateProfile{Name: "x", Config: json.RawMessage(`[]`)})
}
