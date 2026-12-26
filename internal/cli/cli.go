// Package cli implements the command line: the scriptable configurator, the
// service entry point, and the switch to the TUI when called without a command.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/ipc"
	"xtuiconsole/internal/platform"
	"xtuiconsole/internal/tui"
	"xtuiconsole/internal/xconf"
)

// Exit codes, part of the scripting interface.
const (
	exitError       = 1
	exitUsage       = 2
	exitNeedRestart = 3 // change not saved; repeat with --restart or --later
	exitNoService   = 4
)

type exitCode struct {
	code int
	err  error
}

func (e *exitCode) Error() string { return e.err.Error() }
func (e *exitCode) Unwrap() error { return e.err }

var (
	flagJSON   bool
	flagSocket string
	flagLang   string
)

// Main runs the program and returns its exit code.
func Main() int {
	// Cobra refuses to run programs that were double clicked, by default.
	cobra.MousetrapHelpText = ""
	code := run()
	if code != 0 && platform.OwnWindow() {
		fmt.Fprint(os.Stderr, "\n", T("Press Enter to close this window."))
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return code
}

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := root().ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	code := exitError
	if ec, ok := errors.AsType[*exitCode](err); ok {
		code, err = ec.code, ec.err
	} else if errors.Is(err, ipc.ErrNotRunning) {
		code = exitNoService
	}
	if flagJSON {
		e, ok := errors.AsType[*api.Error](err)
		if !ok {
			e = &api.Error{Code: "error", Message: err.Error()}
			if code == exitNoService {
				e.Code = "not_running"
			}
		}
		_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"error": e})
	} else {
		fmt.Fprintln(os.Stderr, "xtui:", Err(err))
		if code == exitNoService {
			fmt.Fprintln(os.Stderr, T("Install it with \"xtui service install\", or run \"xtui serve\"."))
		}
	}
	return code
}

func root() *cobra.Command {
	var o tui.Options
	var waitPID int
	c := &cobra.Command{
		Use:   "xtui",
		Short: "Control panel for xray processes",
		Long: `xtui manages xray processes on servers and clients.

Without a command it opens the interactive configurator. The other commands
configure the running service and are meant for scripts and agents.

Profiles, groups and nodes can be given by name or ID.

Exit codes:
  0  success
  1  error
  2  usage error
  3  not saved: the change needs an xray restart; repeat with --restart or --later
  4  the service is not running`,
		Version: api.Version,
		Args: func(_ *cobra.Command, a []string) error {
			if len(a) > 0 {
				return usage("unknown command %q; see xtui --help", a[0])
			}
			return nil
		},
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRun: func(*cobra.Command, []string) {
			Set(language())
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if waitPID != 0 {
				platform.WaitExit(waitPID)
			}
			o.Socket, o.LangSet = flagSocket, language() != ""
			return tui.Run(cmd.Context(), o)
		},
	}
	c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &exitCode{exitUsage, err} })
	// Used when the program reopens itself as administrator.
	c.Flags().StringVar(&o.Then, "then", "", "")
	c.Flags().StringVar(&o.ImportData, "import-data", "", "")
	c.Flags().IntVar(&waitPID, "wait-pid", 0, "")
	for _, n := range []string{"then", "import-data", "wait-pid"} {
		_ = c.Flags().MarkHidden(n)
	}
	f := c.PersistentFlags()
	f.BoolVar(&flagJSON, "json", false, "machine readable output")
	f.StringVar(&flagSocket, "socket", os.Getenv("XTUI_SOCKET"), "named pipe or Unix socket of the service (env XTUI_SOCKET)")
	f.StringVar(&flagLang, "lang", "", "language: en or zh (env XTUI_LANG)")
	c.AddCommand(serveCmd(), serviceCmd(), statusCmd(), profileCmd(), inboundCmd(), outboundCmd(), ruleCmd(),
		groupCmd(), nodeCmd(), settingsCmd(), keysCmd())
	for _, sub := range c.Commands() {
		if sub.HasSubCommands() {
			// Without this, cobra answers a mistyped subcommand with success.
			sub.RunE = func(cmd *cobra.Command, a []string) error {
				if len(a) > 0 {
					return usage("unknown command %q for %q", a[0], cmd.CommandPath())
				}
				return cmd.Help()
			}
		}
	}
	return c
}

func language() string {
	for _, l := range []string{flagLang, os.Getenv("XTUI_LANG"), Load(platform.UserData())} {
		if l != "" {
			return l
		}
	}
	return ""
}

func serveCmd() *cobra.Command {
	var system bool
	var data string
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the service in the foreground",
		Args:  args(0),
		RunE: func(*cobra.Command, []string) error {
			in, mode := platform.User(), "direct"
			if system {
				in, mode = platform.System(), "service"
			}
			if data != "" {
				in.Data = data
			}
			if flagSocket != "" {
				in.Endpoint.Path = flagSocket
			}
			return platform.Serve(in, mode)
		},
	}
	c.Flags().BoolVar(&system, "system", false, "use the system wide data directory and endpoint")
	c.Flags().StringVar(&data, "data", "", "data directory")
	return c
}

func serviceCmd() *cobra.Command {
	c := &cobra.Command{Use: "service", Short: "Install and control the system service"}
	var from string
	install := &cobra.Command{Use: "install", Short: "Install or upgrade and start the service", Args: args(0),
		RunE: func(*cobra.Command, []string) error {
			if err := platform.Install(from); err != nil {
				return err
			}
			return done(T("Service installed and started."))
		}}
	install.Flags().StringVar(&from, "import-data", "", "seed a first installation from this data directory")
	simple := func(use, short string, f func() error, msg string) *cobra.Command {
		return &cobra.Command{Use: use, Short: short, Args: args(0), RunE: func(*cobra.Command, []string) error {
			if err := f(); err != nil {
				return err
			}
			return done(T(msg))
		}}
	}
	c.AddCommand(install,
		simple("uninstall", "Remove the service, keeping its data", platform.Uninstall, "Service removed; its data was kept."),
		simple("start", "Start the service", platform.StartService, "Service started."),
		simple("stop", "Stop the service", platform.StopService, "Service stopped."),
		&cobra.Command{Use: "status", Short: "Show whether the service is installed", Args: args(0), RunE: func(*cobra.Command, []string) error {
			s := platform.State()
			return show(map[string]string{"state": string(s)}, func(w io.Writer) { fmt.Fprintln(w, s) })
		}})
	return c
}

func done(msg string) error {
	return show(map[string]bool{"ok": true}, func(w io.Writer) { fmt.Fprintln(w, msg) })
}

func show(v any, human func(w io.Writer)) error {
	if flagJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		return e.Encode(v)
	}
	human(os.Stdout)
	return nil
}

func table(w io.Writer, rows [][]string) {
	t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(t, strings.Join(r, "\t"))
	}
	_ = t.Flush()
}

// withClient wraps a command body that needs the service.
func withClient(f func(ctx context.Context, c *ipc.Client, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, _, err := platform.Connect(cmd.Context(), flagSocket)
		if err != nil {
			return err
		}
		return f(cmd.Context(), c, args)
	}
}

func usage(format string, a ...any) error {
	return &exitCode{exitUsage, fmt.Errorf(format, a...)}
}

func args(n int) cobra.PositionalArgs { return ranged(n, n) }

func ranged(lo, hi int) cobra.PositionalArgs {
	return func(c *cobra.Command, a []string) error {
		if len(a) < lo || (hi >= 0 && len(a) > hi) {
			return usage("usage: %s", c.UseLine())
		}
		return nil
	}
}

func statusCmd() *cobra.Command {
	return &cobra.Command{Use: "status", Short: "Show service and xray status", Args: args(0),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, _ []string) error {
			s, err := ipc.Call(ctx, c, api.StatusGet, api.Empty{})
			if err != nil {
				return err
			}
			return show(s, func(w io.Writer) {
				x := s.XrayVer + "  " + s.XrayPath
				if s.XrayError != "" {
					x = s.XrayError
				}
				table(w, [][]string{{"version", s.Version}, {"mode", s.Mode}, {"pid", fmt.Sprint(s.PID)}, {"data", s.DataDir}, {"xray", x}})
			})
		})}
}

func settingsCmd() *cobra.Command {
	c := &cobra.Command{Use: "settings", Short: "Read and change settings"}
	keys := "language, xrayPath, assetDir, ipv4, ipv6, subscriptionHours"
	c.AddCommand(
		&cobra.Command{Use: "get", Short: "Show all settings", Args: args(0),
			RunE: withClient(func(ctx context.Context, c *ipc.Client, _ []string) error {
				s, err := ipc.Call(ctx, c, api.SettingsGet, api.Empty{})
				if err != nil {
					return err
				}
				return show(s, func(w io.Writer) {
					table(w, [][]string{{"language", s.Language}, {"xrayPath", s.XrayPath}, {"assetDir", s.AssetDir},
						{"ipv4", s.IPv4}, {"ipv6", s.IPv6}, {"subscriptionHours", fmt.Sprint(s.SubHours)}})
				})
			})},
		&cobra.Command{Use: "set <key> <value>", Short: "Change a setting (" + keys + ")", Args: args(2),
			RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
				s, err := ipc.Call(ctx, c, api.SettingsGet, api.Empty{})
				if err != nil {
					return err
				}
				doc := xconf.JSON(s)
				if !xconf.Get(doc, a[0]).Exists() {
					return usage("unknown setting %q; valid: %s", a[0], keys)
				}
				if a[0] == "subscriptionHours" {
					doc = xconf.Set(doc, a[0], json.RawMessage(jsonOr(a[1])))
				} else {
					doc = xconf.Set(doc, a[0], a[1])
				}
				if err := json.Unmarshal(doc, &s); err != nil {
					return usage("invalid value %q", a[1])
				}
				if _, err := ipc.Call(ctx, c, api.SettingsSet, s); err != nil {
					return err
				}
				if a[0] == "language" {
					_ = Save(platform.UserData(), s.Language)
				}
				return done(T("Saved."))
			})})
	return c
}

// jsonOr interprets a command line value: JSON if it is valid JSON, a plain
// string otherwise.
func jsonOr(s string) []byte {
	if json.Valid([]byte(s)) {
		return []byte(s)
	}
	return xconf.JSON(s)
}

func keysCmd() *cobra.Command {
	return &cobra.Command{Use: "generate {uuid|reality|shortid|password|vless-encryption}", Short: "Generate credentials", Args: args(1),
		RunE: func(_ *cobra.Command, a []string) error {
			var rows [][]string
			switch a[0] {
			case "uuid":
				rows = [][]string{{"uuid", xconf.NewUUID()}}
			case "reality":
				priv, pub := xconf.NewX25519()
				rows = [][]string{{"privateKey", priv}, {"publicKey", pub}}
			case "shortid":
				rows = [][]string{{"shortId", xconf.NewShortID()}}
			case "password":
				rows = [][]string{{"password", xconf.NewPassword()}}
			case "vless-encryption":
				d := xconf.NewVLESSDecryption()
				e, err := xconf.VLESSEncryption(d)
				if err != nil {
					return err
				}
				rows = [][]string{{"decryption", d}, {"encryption", e}}
			default:
				return usage("unknown kind %q", a[0])
			}
			m := map[string]string{}
			for _, r := range rows {
				m[r[0]] = r[1]
			}
			return show(m, func(w io.Writer) { table(w, rows) })
		}}
}

func readInput(name string) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(name)
}
