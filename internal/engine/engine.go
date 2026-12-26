// Package engine implements the service: it owns the profile and node
// databases and the xray processes. It is driven through package ipc.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/xconf"
)

type Engine struct {
	dir  string
	mode string

	mu        sync.Mutex // guards st and instances
	st        *state
	instances map[string]*instance

	verMu  sync.Mutex
	verKey string
	ver    string

	ip ipCache

	stopOnce sync.Once
	quit     chan struct{}
}

// New opens the data directory. mode is reported to clients.
func New(dir, mode string) (*Engine, error) {
	st, err := loadState(dir)
	if err != nil {
		return nil, err
	}
	e := &Engine{dir: dir, mode: mode, st: st, instances: map[string]*instance{}, quit: make(chan struct{})}
	return e, nil
}

// Run starts autostart profiles and the subscription timer.
func (e *Engine) Run() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, p := range e.st.Profiles {
		if p.Autostart {
			inst, cfg := e.instance(p.ID), p.Config
			go func() { _ = inst.start(context.Background(), cfg, true) }()
		}
	}
	go e.subscriptionLoop()
}

// Close stops all processes.
func (e *Engine) Close() {
	e.stopOnce.Do(func() { close(e.quit) })
	e.mu.Lock()
	all := make([]*instance, 0, len(e.instances))
	for _, i := range e.instances {
		all = append(all, i)
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	for _, i := range all {
		wg.Go(i.stop)
	}
	wg.Wait()
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (e *Engine) settings() api.Settings {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Settings
}

func (e *Engine) instance(id string) *instance {
	i := e.instances[id]
	if i == nil {
		i = &instance{e: e}
		e.instances[id] = i
	}
	return i
}

// commit persists the state; the caller holds mu.
func (e *Engine) commit() error {
	if err := e.st.save(e.dir); err != nil {
		return fail(api.ErrInternal, "cannot save data: %v", err)
	}
	return nil
}

func (e *Engine) profile(id string) (*profile, error) {
	for _, p := range e.st.Profiles {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, fail(api.ErrNotFound, "no such profile: %s", id)
}

// withProfile returns a copy of a profile and its instance.
func (e *Engine) withProfile(id string) (profile, *instance, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.profile(id)
	if err != nil {
		return profile{}, nil, err
	}
	return *p, e.instance(id), nil
}

func (e *Engine) Status(context.Context, api.Empty) (api.Status, error) {
	s := api.Status{Version: api.Version, Protocol: api.Protocol, Mode: e.mode, PID: os.Getpid(), DataDir: e.dir}
	bin, err := findXray(e.settings().XrayPath)
	if err == nil {
		s.XrayPath = bin
		s.XrayVer, err = e.xrayVersion(bin)
	}
	if err != nil {
		s.XrayError = err.Error()
	}
	return s, nil
}

func (e *Engine) GetSettings(context.Context, api.Empty) (api.Settings, error) {
	return e.settings(), nil
}

func (e *Engine) SetSettings(_ context.Context, s api.Settings) (api.Settings, error) {
	for _, p := range []*string{&s.XrayPath, &s.AssetDir, &s.IPv4, &s.IPv6} {
		*p = strings.TrimSpace(*p)
	}
	if s.SubHours < 0 {
		return s, fail(api.ErrBadRequest, "the subscription interval cannot be negative")
	}
	if s.Language != "" && s.Language != "en" && s.Language != "zh" {
		return s, fail(api.ErrBadRequest, "unsupported language %q", s.Language)
	}
	if s.XrayPath != "" {
		if !filepath.IsAbs(s.XrayPath) {
			return s, fail(api.ErrBadRequest, "the xray path must be absolute")
		}
		if _, err := findXray(s.XrayPath); err != nil {
			return s, err
		}
	}
	if s.AssetDir != "" {
		if st, err := os.Stat(s.AssetDir); err != nil || !st.IsDir() {
			return s, fail(api.ErrBadRequest, "not a directory: %s", s.AssetDir)
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Settings = s
	return s, e.commit()
}

func (e *Engine) describe(p *profile, withConfig bool) api.Profile {
	out := api.Profile{ID: p.ID, Name: p.Name, Autostart: p.Autostart, Rev: p.Rev,
		Inbounds: []api.Endpoint{}, Outbounds: []api.Endpoint{}}
	for _, r := range xconf.Get(p.Config, "inbounds").Array() {
		listen := r.Get("listen").String()
		if port := r.Get("port").String(); port != "" {
			listen += ":" + port
		}
		out.Inbounds = append(out.Inbounds, api.Endpoint{Tag: r.Get("tag").String(), Protocol: r.Get("protocol").String(), Address: listen})
	}
	for _, r := range xconf.Get(p.Config, "outbounds").Array() {
		ep := api.Endpoint{Tag: r.Get("tag").String(), Protocol: r.Get("protocol").String()}
		if a := r.Get("settings.address"); a.Exists() && !a.IsArray() && xconf.IsProxy(ep.Protocol) {
			ep.Address = a.String() + ":" + r.Get("settings.port").String()
		}
		if chain, _ := xconf.Chain(p.Config, ep.Tag); len(chain) > 1 {
			ep.Chain = strings.Join(chain, " -> ")
		}
		out.Outbounds = append(out.Outbounds, ep)
	}
	out.Rules = len(xconf.Get(p.Config, "routing.rules").Array())
	var cfg []byte
	out.State, out.PID, out.StartedAt, out.API, out.LastError, cfg = e.instance(p.ID).snapshot()
	if out.State != api.Running {
		out.StartedAt = time.Time{}
	}
	out.Pending = out.State == api.Running && !xconf.Equal(cfg, p.Config)
	if withConfig {
		out.Config = p.Config
	}
	return out
}

func (e *Engine) ListProfiles(context.Context, api.Empty) ([]api.Profile, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []api.Profile{}
	for _, p := range e.st.Profiles {
		out = append(out, e.describe(p, false))
	}
	return out, nil
}

func (e *Engine) GetProfile(_ context.Context, r api.ID) (api.Profile, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.profile(r.ID)
	if err != nil {
		return api.Profile{}, err
	}
	return e.describe(p, true), nil
}

func (e *Engine) checkName(name, except string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fail(api.ErrBadRequest, "the name must not be empty")
	}
	for _, p := range e.st.Profiles {
		if p.ID != except && p.Name == name {
			return "", fail(api.ErrBadRequest, "a profile named %q already exists", name)
		}
	}
	return name, nil
}

// prepare parses and normalizes a config and rejects broken references.
func prepare(raw []byte) (cfg []byte, warnings []string, err error) {
	cfg, err = xconf.ParseObject(raw)
	if err != nil {
		return nil, nil, fail(api.ErrInvalid, "invalid JSON: %v", err)
	}
	cfg, warnings = xconf.Normalize(cfg)
	for _, i := range xconf.Validate(cfg) {
		if i.Fatal {
			return nil, nil, fail(api.ErrInvalid, "%s", i.Msg)
		}
		warnings = append(warnings, i.Msg)
	}
	return cfg, warnings, nil
}

func (e *Engine) CreateProfile(_ context.Context, r api.CreateProfile) (api.Profile, error) {
	raw := []byte(r.Config)
	if len(raw) == 0 {
		switch r.Template {
		case "client", "server", "empty":
		default:
			return api.Profile{}, fail(api.ErrBadRequest, "unknown template %q", r.Template)
		}
		raw = xconf.NewProfile(r.Template)
	}
	cfg, _, err := prepare(raw)
	if err != nil {
		return api.Profile{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	name, err := e.checkName(r.Name, "")
	if err != nil {
		return api.Profile{}, err
	}
	p := &profile{ID: newID(), Name: name, Rev: 1, Config: cfg}
	e.st.Profiles = append(e.st.Profiles, p)
	if err := e.commit(); err != nil {
		return api.Profile{}, err
	}
	return e.describe(p, true), nil
}

func (e *Engine) RenameProfile(_ context.Context, r api.Rename) (api.Empty, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.profile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	if p.Name, err = e.checkName(r.Name, r.ID); err != nil {
		return api.Empty{}, err
	}
	return api.Empty{}, e.commit()
}

func (e *Engine) DeleteProfile(_ context.Context, r api.ID) (api.Empty, error) {
	_, inst, err := e.withProfile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	inst.stop()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Profiles = slices.DeleteFunc(e.st.Profiles, func(p *profile) bool { return p.ID == r.ID })
	delete(e.instances, r.ID)
	return api.Empty{}, e.commit()
}

func (e *Engine) SetAutostart(_ context.Context, r api.Autostart) (api.Empty, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.profile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	p.Autostart = r.On
	return api.Empty{}, e.commit()
}

func (e *Engine) StartProfile(ctx context.Context, r api.ID) (api.Empty, error) {
	p, inst, err := e.withProfile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	return api.Empty{}, inst.start(context.WithoutCancel(ctx), p.Config, false)
}

func (e *Engine) StopProfile(_ context.Context, r api.ID) (api.Empty, error) {
	_, inst, err := e.withProfile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	inst.stop()
	return api.Empty{}, nil
}

func (e *Engine) RestartProfile(ctx context.Context, r api.ID) (api.Empty, error) {
	_, inst, err := e.withProfile(r.ID)
	if err != nil {
		return api.Empty{}, err
	}
	inst.op.Lock()
	defer inst.op.Unlock()
	p, _, err := e.withProfile(r.ID) // the saved config may have changed while waiting
	if err != nil {
		return api.Empty{}, err
	}
	return api.Empty{}, inst.swap(context.WithoutCancel(ctx), p.Config)
}

func (e *Engine) ProfileLogs(_ context.Context, r api.LogsRequest) (api.Logs, error) {
	_, inst, err := e.withProfile(r.ID)
	if err != nil {
		return api.Logs{}, err
	}
	lines, last := inst.logs.since(r.After)
	return api.Logs{Last: last, Lines: lines}, nil
}

// UpdateProfile saves a new config and brings a running process in line with
// it: through the gRPC API where possible, otherwise as decided by the mode.
func (e *Engine) UpdateProfile(ctx context.Context, r api.UpdateProfile) (api.UpdateResult, error) {
	var res api.UpdateResult
	ctx = context.WithoutCancel(ctx) // half-applied changes help nobody
	switch r.Mode {
	case api.ModeAuto, api.ModeRestart, api.ModeLater, api.ModeCheck:
	default:
		return res, fail(api.ErrBadRequest, "unknown mode %q", r.Mode)
	}
	cfg, warnings, err := prepare(r.Config)
	if err != nil {
		return res, err
	}
	res.Warnings = warnings
	_, inst, err := e.withProfile(r.ID)
	if err != nil {
		return res, err
	}
	inst.op.Lock()
	defer inst.op.Unlock()
	p, _, err := e.withProfile(r.ID)
	if err != nil {
		return res, err
	}
	if r.BaseRev != 0 && r.BaseRev != p.Rev {
		return res, fail(api.ErrConflict, "the profile was changed by someone else in the meantime")
	}
	res.Rev = p.Rev
	oldCfg, bin, _, dirty, running := inst.running()

	if !running {
		bin, err = findXray(e.settings().XrayPath)
	}
	if err == nil {
		if terr := e.testConfig(ctx, bin, cfg); terr != nil {
			if running {
				return res, terr
			}
			// A stopped profile may be saved half finished.
			res.Warnings = append(res.Warnings, terr.Error())
		}
	}
	save := func(result string) (api.UpdateResult, error) {
		res.Result = result
		if r.Mode == api.ModeCheck {
			return res, nil
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		sp, err := e.profile(r.ID)
		if err != nil {
			return res, err
		}
		if !xconf.Equal(sp.Config, cfg) || string(sp.Config) != string(cfg) {
			sp.Config = cfg
			sp.Rev++
		}
		res.Rev = sp.Rev
		return res, e.commit()
	}

	if !running {
		return save(api.ResultSaved)
	}
	plan := xconf.Diff(oldCfg, cfg)
	if dirty {
		plan.Restart = append(plan.Restart, api.ReasonUnknownState)
	}
	if plan.Empty() {
		return save(api.ResultUnchanged)
	}
	if !plan.NeedsRestart() {
		if r.Mode == api.ModeCheck {
			return save(api.ResultHot)
		}
		err := inst.hotApply(ctx, plan, cfg)
		if err == nil {
			return save(api.ResultHot)
		}
		// Can happen legitimately, e.g. when rules exceed gRPC's message limit.
		res.Detail = err.Error()
		plan.Restart = []string{api.ReasonHotFailed}
	}
	res.Reasons = plan.Restart
	switch r.Mode {
	case api.ModeRestart:
		if err := inst.swap(ctx, cfg); err != nil {
			return res, err
		}
		return save(api.ResultRestarted)
	case api.ModeLater:
		return save(api.ResultLater)
	default:
		res.Result = api.ResultNeedsConfirm
		return res, nil
	}
}
