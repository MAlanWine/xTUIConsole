package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/ipc"
	"xtuiconsole/internal/qr"
	"xtuiconsole/internal/xconf"
)

func findProfile(ctx context.Context, c *ipc.Client, ref string) (api.Profile, error) {
	all, err := ipc.Call(ctx, c, api.ProfileList, api.Empty{})
	if err != nil {
		return api.Profile{}, err
	}
	for _, p := range all {
		if p.ID == ref || p.Name == ref {
			return ipc.Call(ctx, c, api.ProfileGet, api.ID{ID: p.ID})
		}
	}
	return api.Profile{}, &api.Error{Code: api.ErrNotFound, Message: fmt.Sprintf("no such profile: %s", ref)}
}

// updateFlags are shared by all commands that change a config.
type updateFlags struct{ restart, later, check bool }

func (u *updateFlags) add(c *cobra.Command) {
	c.Flags().BoolVar(&u.restart, "restart", false, "restart xray if the change needs it")
	c.Flags().BoolVar(&u.later, "later", false, "save, but leave a needed restart for later")
	c.Flags().BoolVar(&u.check, "check", false, "only report what would happen")
	c.MarkFlagsMutuallyExclusive("restart", "later", "check")
}

func (u *updateFlags) mode() string {
	switch {
	case u.restart:
		return api.ModeRestart
	case u.later:
		return api.ModeLater
	case u.check:
		return api.ModeCheck
	}
	return api.ModeAuto
}

func (u *updateFlags) update(ctx context.Context, c *ipc.Client, p api.Profile, cfg []byte) error {
	res, err := ipc.Call(ctx, c, api.ProfileUpdate, api.UpdateProfile{ID: p.ID, BaseRev: p.Rev, Config: cfg, Mode: u.mode()})
	if err != nil {
		return err
	}
	if res.Result == api.ResultNeedsConfirm && !u.check {
		if flagJSON {
			_ = show(res, nil)
		}
		var why []string
		for _, r := range res.Reasons {
			why = append(why, Reason(r))
		}
		msg := T("Not saved: this change needs a restart of xray.") + " (" + strings.Join(why, ", ") + ")"
		if res.Detail != "" {
			msg += "\n" + res.Detail
		}
		return &exitCode{exitNeedRestart, errors.New(msg + "\n" + T("Repeat with --restart or --later."))}
	}
	return show(res, func(w io.Writer) {
		for _, m := range res.Warnings {
			fmt.Fprintln(os.Stderr, T("Warning: %s", Message(m)))
		}
		if u.check {
			fmt.Fprintln(w, res.Result, strings.Join(res.Reasons, ","))
			return
		}
		fmt.Fprintln(w, Result(res.Result))
	})
}

// edit builds a command body that transforms the config of the profile named
// by the first argument.
func (u *updateFlags) edit(f func(ctx context.Context, c *ipc.Client, cfg []byte, args []string) ([]byte, error)) func(*cobra.Command, []string) error {
	return withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
		p, err := findProfile(ctx, c, a[0])
		if err != nil {
			return err
		}
		cfg, err := f(ctx, c, p.Config, a[1:])
		if err != nil {
			return err
		}
		return u.update(ctx, c, p, cfg)
	})
}

// resolvePath lets scripts address list entries by tag, as in
// "inbounds.my-in.port" or "routing.balancers.b1.selector".
func resolvePath(cfg []byte, path string) (string, error) {
	for _, list := range []string{"inbounds", "outbounds", "routing.balancers"} {
		rest, ok := strings.CutPrefix(path, list+".")
		if !ok {
			continue
		}
		head, _, _ := strings.Cut(rest, ".")
		if _, err := strconv.Atoi(head); err == nil {
			return path, nil
		}
		best, idx := "", -1
		for i, r := range xconf.Get(cfg, list).Array() {
			t := r.Get("tag").String()
			if len(t) > len(best) && (rest == t || strings.HasPrefix(rest, t+".")) {
				best, idx = t, i
			}
		}
		if idx < 0 {
			return "", fmt.Errorf("no entry of %s matches %q", list, rest)
		}
		return list + "." + strconv.Itoa(idx) + rest[len(best):], nil
	}
	return path, nil
}

func profileCmd() *cobra.Command {
	c := &cobra.Command{Use: "profile", Short: "Manage xray configs and their processes"}

	list := &cobra.Command{Use: "list", Short: "List profiles", Args: args(0),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, _ []string) error {
			all, err := ipc.Call(ctx, c, api.ProfileList, api.Empty{})
			if err != nil {
				return err
			}
			return show(all, func(w io.Writer) {
				rows := [][]string{{"ID", "NAME", "STATE", "PID", "AUTOSTART", "IN", "OUT", "RULES", ""}}
				for _, p := range all {
					note := p.LastError
					if p.Pending {
						note = T("restart pending")
					}
					rows = append(rows, []string{p.ID, p.Name, p.State, fmt.Sprint(p.PID), fmt.Sprint(p.Autostart),
						fmt.Sprint(len(p.Inbounds)), fmt.Sprint(len(p.Outbounds)), fmt.Sprint(p.Rules), firstLine(note)})
				}
				table(w, rows)
			})
		})}

	var outFile string
	export := &cobra.Command{Use: "export <profile>", Aliases: []string{"show"}, Short: "Print the xray config", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			if outFile != "" {
				if err := os.WriteFile(outFile, xconf.Pretty(p.Config), 0o600); err != nil {
					return err
				}
				return done(T("Saved."))
			}
			_, err = os.Stdout.Write(xconf.Pretty(p.Config))
			return err
		})}
	export.Flags().StringVarP(&outFile, "output", "o", "", "write to a file")

	var template string
	create := &cobra.Command{Use: "create <name> [config.json|-]", Short: "Create a profile from a template or an xray config", Args: ranged(1, 2),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			q := api.CreateProfile{Name: a[0], Template: template}
			if len(a) == 2 {
				b, err := readInput(a[1])
				if err != nil {
					return err
				}
				if q.Config, err = xconf.ParseObject(b); err != nil {
					return err
				}
			}
			p, err := ipc.Call(ctx, c, api.ProfileCreate, q)
			if err != nil {
				return err
			}
			return show(p, func(w io.Writer) { fmt.Fprintln(w, p.ID) })
		})}
	create.Flags().StringVar(&template, "template", "client", "client, server or empty")

	var u updateFlags
	replace := &cobra.Command{Use: "import <profile> <config.json|->", Short: "Replace the config of a profile", Args: args(2),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, _ []byte, a []string) ([]byte, error) {
			b, err := readInput(a[0])
			if err != nil {
				return nil, err
			}
			return xconf.ParseObject(b)
		})}
	set := &cobra.Command{Use: "set <profile> <path> <value>", Short: "Set one config value; entries may be addressed by tag", Args: args(3),
		Long: `Set one value in the config. The value is taken as JSON if it is valid JSON
and as a string otherwise. List entries can be addressed by index or tag:

  xtui profile set home inbounds.socks.port 1080
  xtui profile set home log.loglevel info --restart`,
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			path, err := resolvePath(cfg, a[0])
			if err != nil {
				return nil, err
			}
			return xconf.Set(cfg, path, json.RawMessage(jsonOr(a[1]))), nil
		})}
	unset := &cobra.Command{Use: "unset <profile> <path>", Short: "Remove one config value", Args: args(2),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			path, err := resolvePath(cfg, a[0])
			if err != nil {
				return nil, err
			}
			if !xconf.Get(cfg, path).Exists() {
				return nil, fmt.Errorf("nothing at %s", a[0])
			}
			return xconf.Del(cfg, path), nil
		})}
	for _, x := range []*cobra.Command{replace, set, unset} {
		u.add(x)
	}

	action := func(use, short string, m api.Method[api.ID, api.Empty]) *cobra.Command {
		return &cobra.Command{Use: use + " <profile>", Short: short, Args: args(1),
			RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
				p, err := findProfile(ctx, c, a[0])
				if err != nil {
					return err
				}
				if _, err := ipc.Call(ctx, c, m, api.ID{ID: p.ID}); err != nil {
					return err
				}
				return done(T("Done."))
			})}
	}
	rename := &cobra.Command{Use: "rename <profile> <name>", Short: "Rename a profile", Args: args(2),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			if _, err := ipc.Call(ctx, c, api.ProfileRename, api.Rename{ID: p.ID, Name: a[1]}); err != nil {
				return err
			}
			return done(T("Done."))
		})}
	autostart := &cobra.Command{Use: "autostart <profile> <on|off>", Short: "Start the profile together with the service", Args: args(2),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			on, err := onOff(a[1])
			if err != nil {
				return err
			}
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			if _, err := ipc.Call(ctx, c, api.ProfileAutostart, api.Autostart{ID: p.ID, On: on}); err != nil {
				return err
			}
			return done(T("Done."))
		})}

	var follow bool
	logs := &cobra.Command{Use: "logs <profile>", Short: "Show xray output", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			for after := int64(0); ; {
				l, err := ipc.Call(ctx, c, api.ProfileLogs, api.LogsRequest{ID: p.ID, After: after})
				if err != nil {
					return err
				}
				for _, s := range l.Lines {
					fmt.Println(s)
				}
				if after = l.Last; !follow {
					return nil
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(500 * time.Millisecond):
				}
			}
		})}
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines")

	var withQR bool
	links := &cobra.Command{Use: "links <profile>", Short: "Show share links of all inbounds", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			l, err := ipc.Call(ctx, c, api.ProfileLinks, api.ID{ID: p.ID})
			if err != nil {
				return err
			}
			return show(l, func(w io.Writer) { printLinks(w, l, withQR) })
		})}
	links.Flags().BoolVar(&withQR, "qr", false, "also draw QR codes")

	c.AddCommand(list, create, export, replace, set, unset,
		action("start", "Start xray with this profile", api.ProfileStart),
		action("stop", "Stop xray", api.ProfileStop),
		action("restart", "Restart xray with the saved config", api.ProfileRestart),
		action("delete", "Stop and delete a profile", api.ProfileDelete),
		rename, autostart, logs, links)
	return c
}

func printLinks(w io.Writer, l api.Links, withQR bool) {
	if l.IPv4 == "" && l.IPv6 == "" {
		fmt.Fprintln(os.Stderr, T("Could not determine the public address; set it with \"xtui settings set ipv4 ...\"."))
	}
	for _, in := range l.Inbounds {
		fmt.Fprintf(w, "# %s (%s %s)\n", in.Tag, in.Protocol, in.Listen)
		if in.Error != "" {
			fmt.Fprintf(w, "#   %s\n", in.Error)
		}
		for _, u := range in.Users {
			for _, s := range []string{u.V4, u.V6} {
				if s == "" {
					continue
				}
				fmt.Fprintln(w, s)
				if withQR {
					if lines, _, err := qr.Render(s, false); err == nil {
						fmt.Fprintln(w, strings.Join(lines, "\n"))
					}
				}
			}
		}
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

func onOff(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on", "true", "1", "yes":
		return true, nil
	case "off", "false", "0", "no":
		return false, nil
	}
	return false, usage("expected on or off, got %q", s)
}

func indexByTag(cfg []byte, side, tag string) (int, error) {
	for i, r := range xconf.Get(cfg, side).Array() {
		if r.Get("tag").String() == tag {
			return i, nil
		}
	}
	return 0, fmt.Errorf("no such entry in %s: %s", side, tag)
}

func listSide(side string) func(*cobra.Command, []string) error {
	return withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
		p, err := findProfile(ctx, c, a[0])
		if err != nil {
			return err
		}
		if flagJSON {
			return show(xconf.RawList(xconf.Items(p.Config, side)), nil)
		}
		eps := p.Inbounds
		if side == "outbounds" {
			eps = p.Outbounds
		}
		rows := [][]string{{"TAG", "PROTOCOL", "ADDRESS", ""}}
		for i, e := range eps {
			note := e.Chain
			if side == "outbounds" && i == 0 {
				note = strings.TrimSpace("default " + note)
			}
			rows = append(rows, []string{e.Tag, e.Protocol, e.Address, note})
		}
		table(os.Stdout, rows)
		return nil
	})
}

func removeSide(u *updateFlags, side string) func(*cobra.Command, []string) error {
	return u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
		i, err := indexByTag(cfg, side, a[0])
		if err != nil {
			return nil, err
		}
		return xconf.SetItems(cfg, side, slices.Delete(xconf.Items(cfg, side), i, i+1)), nil
	})
}

// source describes where a new inbound or outbound comes from.
type source struct{ file, link, node string }

func (s *source) add(c *cobra.Command) {
	c.Flags().StringVar(&s.file, "file", "", "JSON object of the entry, - for stdin")
	c.Flags().StringVar(&s.link, "link", "", "share link")
	c.Flags().StringVar(&s.node, "node", "", "node from the library, as group/node")
	c.MarkFlagsOneRequired("file", "link", "node")
	c.MarkFlagsMutuallyExclusive("file", "link", "node")
}

func (s *source) outbound(ctx context.Context, c *ipc.Client) (out []byte, name string, err error) {
	switch {
	case s.link != "":
		n, err := xconf.ParseLink(s.link)
		return n.Outbound, n.Name, err
	case s.node != "":
		n, err := findNode(ctx, c, s.node)
		return n.Outbound, n.Name, err
	}
	b, err := readInput(s.file)
	if err != nil {
		return nil, "", err
	}
	b, err = xconf.ParseObject(b)
	return b, xconf.Get(b, "tag").String(), err
}

func inboundCmd() *cobra.Command {
	c := &cobra.Command{Use: "inbound", Short: "Edit the inbounds of a profile"}
	var u updateFlags
	var src source
	var opt xconf.InboundOptions
	var pp bool
	add := &cobra.Command{Use: "add <profile>", Short: "Add an inbound from JSON, or derive it from a node", Args: args(1),
		RunE: u.edit(func(ctx context.Context, c *ipc.Client, cfg []byte, _ []string) ([]byte, error) {
			in, name, err := src.outbound(ctx, c)
			if err != nil {
				return nil, err
			}
			if src.file == "" {
				if opt.Listen == "" {
					return nil, usage("--listen is required when importing a node as inbound")
				}
				var notes []string
				if in, notes, err = xconf.OutboundToInbound(in, opt); err != nil {
					return nil, err
				}
				for _, n := range notes {
					fmt.Fprintln(os.Stderr, T("Note: %s", Message(n)))
				}
			}
			if pp {
				in = xconf.Set(in, "streamSettings.sockopt.acceptProxyProtocol", true)
			}
			if opt.Tag != "" {
				name = opt.Tag
			}
			cfg, _ = xconf.AddInbound(cfg, in, name)
			return cfg, nil
		})}
	src.add(add)
	f := add.Flags()
	f.StringVar(&opt.Listen, "listen", "", "listen address, e.g. 0.0.0.0 or ::")
	f.IntVar(&opt.Port, "port", 0, "listen port (default: the node's port)")
	f.StringVar(&opt.Tag, "tag", "", "tag of the new inbound")
	f.StringVar(&opt.PrivateKey, "private-key", "", "REALITY private key (default: generate)")
	f.StringVar(&opt.Target, "target", "", "REALITY target (default: <sni>:443)")
	f.StringVar(&opt.CertFile, "cert", "", "TLS certificate file")
	f.StringVar(&opt.KeyFile, "key", "", "TLS key file")
	f.BoolVar(&pp, "proxy-protocol", false, "accept PROXY protocol")
	rm := &cobra.Command{Use: "remove <profile> <tag>", Aliases: []string{"rm"}, Short: "Remove an inbound", Args: args(2), RunE: removeSide(&u, "inbounds")}
	proxy := &cobra.Command{Use: "proxy-protocol <profile> <tag> <on|off>", Short: "Require the PROXY protocol header on an inbound", Args: args(3),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			on, err := onOff(a[1])
			if err != nil {
				return nil, err
			}
			i, err := indexByTag(cfg, "inbounds", a[0])
			if err != nil {
				return nil, err
			}
			path := fmt.Sprintf("inbounds.%d.streamSettings.sockopt.acceptProxyProtocol", i)
			if on {
				return xconf.Set(cfg, path, true), nil
			}
			return xconf.Del(cfg, path), nil
		})}
	for _, x := range []*cobra.Command{add, rm, proxy} {
		u.add(x)
	}
	c.AddCommand(&cobra.Command{Use: "list <profile>", Short: "List inbounds", Args: args(1), RunE: listSide("inbounds")}, add, rm, proxy)
	return c
}

func outboundCmd() *cobra.Command {
	c := &cobra.Command{Use: "outbound", Short: "Edit the outbounds of a profile"}
	var u updateFlags
	var src source
	var tag, via string
	add := &cobra.Command{Use: "add <profile>", Short: "Add an outbound from JSON, a share link or the node library", Args: args(1),
		RunE: u.edit(func(ctx context.Context, c *ipc.Client, cfg []byte, _ []string) ([]byte, error) {
			out, name, err := src.outbound(ctx, c)
			if err != nil {
				return nil, err
			}
			if tag != "" {
				name = tag
			}
			if via != "" {
				out = xconf.Set(out, "streamSettings.sockopt.dialerProxy", via)
			}
			cfg, _, _ = xconf.AddOutbound(cfg, out, name)
			return cfg, nil
		})}
	src.add(add)
	add.Flags().StringVar(&tag, "tag", "", "tag of the new outbound")
	add.Flags().StringVar(&via, "via", "", "chain: reach the server through this outbound")
	rm := &cobra.Command{Use: "remove <profile> <tag>", Aliases: []string{"rm"}, Short: "Remove an outbound", Args: args(2), RunE: removeSide(&u, "outbounds")}
	chain := &cobra.Command{Use: "chain <profile> <tag> <via|none>", Short: "Send an outbound's traffic through another outbound", Args: args(3),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			i, err := indexByTag(cfg, "outbounds", a[0])
			if err != nil {
				return nil, err
			}
			path := fmt.Sprintf("outbounds.%d.streamSettings.sockopt.dialerProxy", i)
			if a[1] == "none" {
				return xconf.Del(cfg, path), nil
			}
			return xconf.Set(cfg, path, a[1]), nil
		})}
	def := &cobra.Command{Use: "default <profile> <tag>", Short: "Make an outbound the default route", Args: args(2),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			i, err := indexByTag(cfg, "outbounds", a[0])
			if err != nil {
				return nil, err
			}
			items := xconf.Items(cfg, "outbounds")
			it := items[i]
			return xconf.SetItems(cfg, "outbounds", slices.Insert(slices.Delete(items, i, i+1), 0, it)), nil
		})}
	for _, x := range []*cobra.Command{add, rm, chain, def} {
		u.add(x)
	}
	c.AddCommand(&cobra.Command{Use: "list <profile>", Short: "List outbounds", Args: args(1), RunE: listSide("outbounds")}, add, rm, chain, def)
	return c
}

func ruleCmd() *cobra.Command {
	c := &cobra.Command{Use: "rule", Short: "Edit the routing rules of a profile"}
	const path = "routing.rules"
	list := &cobra.Command{Use: "list <profile>", Short: "List routing rules in evaluation order", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			p, err := findProfile(ctx, c, a[0])
			if err != nil {
				return err
			}
			items := xconf.Items(p.Config, path)
			return show(xconf.RawList(items), func(w io.Writer) {
				rows := [][]string{{"#", "TAG", "MATCH", "TARGET"}}
				for i, r := range items {
					rows = append(rows, []string{fmt.Sprint(i + 1), xconf.Get(r, "ruleTag").String(), xconf.RuleSummary(r), xconf.RuleTarget(r)})
				}
				table(w, rows)
			})
		})}
	var u updateFlags
	var file, to, balancer, tag, network, port, sourcePort string
	var domain, ip, source, inbound, protocol, user []string
	var at int
	add := &cobra.Command{Use: "add <profile>", Short: "Add a routing rule", Args: args(1),
		Example: "  xtui rule add home --domain geosite:cn --ip geoip:cn --to direct --at 1",
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, _ []string) ([]byte, error) {
			var rule []byte
			if file != "" {
				b, err := readInput(file)
				if err != nil {
					return nil, err
				}
				if rule, err = xconf.ParseObject(b); err != nil {
					return nil, err
				}
			} else {
				if (to == "") == (balancer == "") {
					return nil, usage("give either --to or --balancer")
				}
				rule = xconf.JSON(xconf.Obj{}.Opt("ruleTag", tag).Opt("domain", domain).Opt("ip", ip).Opt("port", port).
					Opt("network", network).Opt("source", source).Opt("sourcePort", sourcePort).Opt("user", user).
					Opt("inboundTag", inbound).Opt("protocol", protocol).Opt("outboundTag", to).Opt("balancerTag", balancer))
			}
			items := xconf.Items(cfg, path)
			if at < 0 || at > len(items)+1 {
				return nil, usage("--at must be between 1 and %d", len(items)+1)
			}
			if at == 0 {
				at = len(items) + 1
			}
			return xconf.SetItems(cfg, path, slices.Insert(items, at-1, rule)), nil
		})}
	f := add.Flags()
	f.StringVar(&file, "file", "", "JSON object of the rule, - for stdin")
	f.StringVar(&to, "to", "", "target outbound tag")
	f.StringVar(&balancer, "balancer", "", "target balancer tag")
	f.StringVar(&tag, "tag", "", "rule tag")
	f.StringSliceVar(&domain, "domain", nil, "domains, e.g. geosite:cn or domain:example.com")
	f.StringSliceVar(&ip, "ip", nil, "target IPs, e.g. geoip:cn or 10.0.0.0/8")
	f.StringVar(&port, "port", "", "target ports, e.g. 53,443,1000-2000")
	f.StringVar(&network, "network", "", "tcp, udp or tcp,udp")
	f.StringSliceVar(&source, "source", nil, "source IPs")
	f.StringVar(&sourcePort, "source-port", "", "source ports")
	f.StringSliceVar(&inbound, "inbound", nil, "inbound tags")
	f.StringSliceVar(&protocol, "protocol", nil, "sniffed protocols: http, tls, quic, bittorrent")
	f.StringSliceVar(&user, "user", nil, "user emails")
	f.IntVar(&at, "at", 0, "position, 1 = first (default: last)")

	pick := func(cfg []byte, ref string) (int, [][]byte, error) {
		items := xconf.Items(cfg, path)
		if n, err := strconv.Atoi(ref); err == nil && n >= 1 && n <= len(items) {
			return n - 1, items, nil
		}
		for i, r := range items {
			if xconf.Get(r, "ruleTag").String() == ref {
				return i, items, nil
			}
		}
		return 0, nil, fmt.Errorf("no such rule: %s", ref)
	}
	rm := &cobra.Command{Use: "remove <profile> <number|tag>", Aliases: []string{"rm"}, Short: "Remove a rule", Args: args(2),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			i, items, err := pick(cfg, a[0])
			if err != nil {
				return nil, err
			}
			return xconf.SetItems(cfg, path, slices.Delete(items, i, i+1)), nil
		})}
	move := &cobra.Command{Use: "move <profile> <number|tag> <position>", Short: "Change the evaluation order", Args: args(3),
		RunE: u.edit(func(_ context.Context, _ *ipc.Client, cfg []byte, a []string) ([]byte, error) {
			i, items, err := pick(cfg, a[0])
			if err != nil {
				return nil, err
			}
			n, err := strconv.Atoi(a[1])
			if err != nil || n < 1 || n > len(items) {
				return nil, usage("the position must be between 1 and %d", len(items))
			}
			it := items[i]
			return xconf.SetItems(cfg, path, slices.Insert(slices.Delete(items, i, i+1), n-1, it)), nil
		})}
	for _, x := range []*cobra.Command{add, rm, move} {
		u.add(x)
	}
	c.AddCommand(list, add, rm, move)
	return c
}
