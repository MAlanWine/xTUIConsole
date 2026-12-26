package engine

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/xconf"
)

// instance supervises the xray process of one profile.
type instance struct {
	e    *Engine
	logs logBuf

	// op serialises start, stop and config changes. Fields below are guarded
	// by mu, which is only held briefly so that status queries never block.
	op sync.Mutex

	mu        sync.Mutex
	state     string
	proc      *process
	startedAt time.Time
	lastErr   string
	cfg       []byte // the config the process is running, nil when stopped
	addr      string // API address
	bin       string // binary the process was started from
	dirty     bool   // a failed hot update left the process in an unknown state
	cancel    context.CancelFunc
	delay     time.Duration // before the next automatic restart
}

// process is one run of the xray binary.
type process struct {
	cmd  *exec.Cmd
	done chan struct{} // closed after exit
	code int
}

func (i *instance) snapshot() (st string, pid int, since time.Time, addr, lastErr string, cfg []byte) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.proc != nil && i.state == api.Running {
		pid = i.proc.cmd.Process.Pid
	}
	st = i.state
	if st == "" {
		st = api.Stopped
	}
	return st, pid, i.startedAt, i.addr, i.lastErr, i.cfg
}

func (i *instance) set(state, lastErr string) {
	i.mu.Lock()
	i.state, i.lastErr = state, lastErr
	i.mu.Unlock()
}

// running returns what is needed to talk to the live process.
func (i *instance) running() (cfg []byte, bin, addr string, dirty, ok bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.cfg, i.bin, i.addr, i.dirty, i.state == api.Running
}

// run starts the process and returns once it has been spawned.
func (i *instance) run(bin string, cfg []byte) (*process, error) {
	cmd := i.e.xrayCmd(context.Background(), bin, "run", "-format", "json", "-c", "stdin:")
	bindLifetime(cmd)
	// The config goes through stdin so that keys never touch the disk again.
	cmd.Stdin = bytes.NewReader(cfg)
	cmd.Stdout, cmd.Stderr = &i.logs, &i.logs
	cmd.WaitDelay = 2 * time.Second
	p := &process{cmd: cmd, done: make(chan struct{})}
	ch := make(chan error)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		if err == nil {
			started(cmd.Process)
		}
		ch <- err
		if err == nil {
			_ = cmd.Wait()
			p.code = cmd.ProcessState.ExitCode()
			close(p.done)
		}
	}()
	return p, <-ch
}

// launch brings up cfg and waits until xray is serving. The caller holds op.
func (i *instance) launch(ctx context.Context, cfg []byte) error {
	bin, err := findXray(i.e.settings().XrayPath)
	if err != nil {
		return err
	}
	addr, err := freeAddr()
	if err != nil {
		return err
	}
	rt, addr := xconf.Runtime(cfg, addr)
	_, mark := i.logs.since(0)
	i.logs.note("starting " + bin)
	p, err := i.run(bin, rt)
	if err != nil {
		return fail(api.ErrStartFailed, "cannot run %s: %v", bin, err)
	}
	if err := i.waitReady(ctx, p, addr, mark); err != nil {
		stopProcess(p)
		return err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	i.mu.Lock()
	if i.cancel != nil {
		i.cancel()
	}
	i.state, i.proc, i.startedAt, i.lastErr = api.Running, p, time.Now(), ""
	i.cfg, i.addr, i.bin, i.dirty, i.cancel = cfg, addr, bin, false, cancel
	i.mu.Unlock()
	go i.supervise(runCtx, p, cfg)
	return nil
}

func (i *instance) waitReady(ctx context.Context, p *process, addr string, mark int64) error {
	network := "tcp"
	if strings.HasPrefix(addr, "/") || strings.HasPrefix(addr, "@") {
		network = "unix"
	}
	deadline := time.After(30 * time.Second) // large geo files on slow disks
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var up time.Time
	for {
		select {
		case <-p.done:
			lines, _ := i.logs.since(mark)
			return fail(api.ErrStartFailed, "%s", failureText(strings.Join(lines, "\n")))
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return fail(api.ErrStartFailed, "xray did not open its API port in time")
		case <-tick.C:
		}
		if up.IsZero() {
			c, err := net.DialTimeout(network, addr, time.Second)
			if err != nil {
				continue
			}
			c.Close()
			up = time.Now()
		}
		// The API opens before the inbounds do, so give xray a moment to fail
		// on an occupied port. The "started" line only shows at log level
		// warning or below.
		lines, _ := i.logs.since(mark)
		for _, l := range lines {
			if strings.Contains(l, "core: Xray ") && strings.HasSuffix(l, " started") {
				return nil
			}
		}
		if time.Since(up) > 500*time.Millisecond {
			return nil
		}
	}
}

// supervise restarts the process with growing delays when it dies.
func (i *instance) supervise(ctx context.Context, p *process, cfg []byte) {
	select {
	case <-ctx.Done():
		return
	case <-p.done:
	}
	i.mu.Lock()
	stable := time.Since(i.startedAt) > time.Minute
	i.mu.Unlock()
	i.crashed(ctx, fmt.Sprintf("xray exited unexpectedly (code %d)", p.code), cfg, stable)
}

func (i *instance) crashed(ctx context.Context, reason string, cfg []byte, stable bool) {
	i.op.Lock()
	if ctx.Err() != nil { // stopped or reconfigured meanwhile
		i.op.Unlock()
		return
	}
	i.logs.note(reason)
	i.set(api.Restarting, reason)
	i.op.Unlock()

	i.mu.Lock()
	if stable || i.delay == 0 {
		i.delay = time.Second
	} else {
		i.delay = min(i.delay*2, 30*time.Second)
	}
	delay := i.delay
	i.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		i.op.Lock()
		if ctx.Err() != nil {
			i.op.Unlock()
			return
		}
		err := i.launch(ctx, cfg)
		if err == nil {
			i.op.Unlock()
			return
		}
		i.set(api.Restarting, err.Error())
		i.op.Unlock()
		i.logs.note("restart failed: " + err.Error())
		delay = min(delay*2, 30*time.Second)
	}
}

// start launches cfg unless already running. With retry, a failure is retried
// in the background; used at boot, where the network may not be up yet.
func (i *instance) start(ctx context.Context, cfg []byte, retry bool) error {
	i.op.Lock()
	defer i.op.Unlock()
	if _, _, _, _, ok := i.running(); ok {
		return nil
	}
	i.stopLocked()
	i.set(api.Starting, "")
	err := i.launch(ctx, cfg)
	if err == nil {
		return nil
	}
	i.set(api.Failed, err.Error())
	if retry {
		runCtx, cancel := context.WithCancel(context.Background())
		i.mu.Lock()
		i.cancel = cancel
		i.mu.Unlock()
		go i.crashed(runCtx, err.Error(), cfg, true)
	}
	return err
}

func (i *instance) stop() {
	i.mu.Lock()
	if i.cancel != nil {
		i.cancel() // interrupts a pending restart so that op becomes free
	}
	i.mu.Unlock()
	i.op.Lock()
	defer i.op.Unlock()
	i.stopLocked()
}

func (i *instance) stopLocked() {
	i.mu.Lock()
	if i.cancel != nil {
		i.cancel()
		i.cancel = nil
	}
	p := i.proc
	i.mu.Unlock()
	if p != nil {
		stopProcess(p)
		i.logs.note("stopped")
	}
	i.mu.Lock()
	i.state, i.proc, i.cfg, i.addr, i.dirty, i.lastErr = api.Stopped, nil, nil, "", false, ""
	i.mu.Unlock()
}

// swap restarts with a new config and falls back to the old one if the new one
// does not come up, so that a bad change cannot take a remote server offline.
// The caller holds op.
func (i *instance) swap(ctx context.Context, cfg []byte) error {
	old, _, _, _, wasRunning := i.running()
	i.stopLocked()
	i.set(api.Starting, "")
	err := i.launch(ctx, cfg)
	if err == nil {
		return nil
	}
	if !wasRunning {
		i.set(api.Failed, err.Error())
		return err
	}
	i.logs.note("new config failed, reverting: " + err.Error())
	if rerr := i.launch(ctx, old); rerr != nil {
		i.set(api.Failed, rerr.Error())
		return fail(api.ErrStartFailed, "%v; reverting to the previous config also failed: %v", err, rerr)
	}
	return fail(api.ErrReverted, "%v", err)
}

func stopProcess(p *process) {
	select {
	case <-p.done:
		return
	default:
	}
	terminate(p.cmd.Process)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

// hotApply executes a plan through the gRPC API. If a step fails, everything
// touched so far is put back; if that fails too, the instance becomes dirty.
// The caller holds op.
func (i *instance) hotApply(ctx context.Context, plan *xconf.Plan, cfg []byte) error {
	old, bin, addr, _, _ := i.running()
	call := func(cmd string, payload any) error { return i.e.apiCall(ctx, bin, addr, cmd, payload) }

	if err := applyPlan(call, plan); err != nil {
		if rerr := restore(call, plan, old); rerr != nil {
			i.logs.note("could not undo a failed hot update: " + rerr.Error())
			i.mu.Lock()
			i.dirty = true
			i.mu.Unlock()
		}
		return err
	}
	i.mu.Lock()
	i.cfg = cfg
	i.mu.Unlock()
	i.logs.note("config hot-applied")
	return nil
}

type caller func(cmd string, payload any) error

func list(key string, items ...[]byte) xconf.Obj {
	return xconf.Obj{}.Set(key, xconf.RawList(items))
}

func tagList(key string, tags ...string) xconf.Obj {
	var l []xconf.Obj
	for _, t := range tags {
		l = append(l, xconf.Obj{}.Set("tag", t))
	}
	return xconf.Obj{}.Set(key, l)
}

// applyPlan orders the steps so that rules never point at missing outbounds
// and new inbounds only open once their routing is in place.
func applyPlan(call caller, p *xconf.Plan) error {
	for _, o := range p.ReplaceOutbound {
		// One by one: a replaced default outbound must be re-added before any
		// other, since xray promotes the next added handler to default.
		if err := call("rmo", tagList("outbounds", xconf.Get(o, "tag").String())); err != nil {
			return err
		}
		if err := call("ado", list("outbounds", o)); err != nil {
			return err
		}
	}
	if len(p.AddOutbounds) > 0 {
		if err := call("ado", list("outbounds", p.AddOutbounds...)); err != nil {
			return err
		}
	}
	if p.Routing != nil {
		if err := call("adrules", xconf.Obj{}.Set("routing", p.Routing)); err != nil {
			return err
		}
	}
	if len(p.RemoveOutbounds) > 0 {
		if err := call("rmo", tagList("outbounds", p.RemoveOutbounds...)); err != nil {
			return err
		}
	}
	if len(p.RemoveInbounds) > 0 {
		if err := call("rmi", tagList("inbounds", p.RemoveInbounds...)); err != nil {
			return err
		}
	}
	if len(p.AddInbounds) > 0 {
		return call("adi", list("inbounds", p.AddInbounds...))
	}
	return nil
}

func restore(call caller, p *xconf.Plan, old []byte) error {
	touched := func(side string, gone []string, defs ...[]byte) (tags []string, was [][]byte) {
		set := map[string]bool{}
		for _, t := range gone {
			set[t] = true
		}
		for _, d := range defs {
			set[xconf.Get(d, "tag").String()] = true
		}
		for t := range set {
			tags = append(tags, t)
		}
		for _, o := range xconf.Items(old, side) {
			if set[xconf.Get(o, "tag").String()] {
				was = append(was, o)
			}
		}
		return
	}
	// Removals may name handlers that are already gone, so their errors do not
	// matter; a handler that is still there makes the following add fail.
	tags, was := touched("outbounds", p.RemoveOutbounds, append(append([][]byte{}, p.ReplaceOutbound...), p.AddOutbounds...)...)
	for _, t := range tags {
		_ = call("rmo", tagList("outbounds", t))
	}
	for _, o := range was { // config order, so the default outbound comes first
		if err := call("ado", list("outbounds", o)); err != nil {
			return err
		}
	}
	if p.Routing != nil {
		r := []byte(xconf.Get(old, "routing").Raw)
		if len(r) == 0 {
			r = []byte(`{"rules":[]}`)
		}
		if err := call("adrules", xconf.Obj{}.Set("routing", xconf.Raw(r))); err != nil {
			return err
		}
	}
	tags, was = touched("inbounds", p.RemoveInbounds, p.AddInbounds...)
	for _, t := range tags {
		_ = call("rmi", tagList("inbounds", t))
	}
	for _, in := range was {
		if err := call("adi", list("inbounds", in)); err != nil {
			return err
		}
	}
	return nil
}
