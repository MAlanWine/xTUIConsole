package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/ipc"
	"xtuiconsole/internal/xconf"
)

func notFound(kind, ref string) error {
	return &api.Error{Code: api.ErrNotFound, Message: fmt.Sprintf("no such %s: %s", kind, ref)}
}

func findGroup(ctx context.Context, c *ipc.Client, ref string) (api.Group, error) {
	all, err := ipc.Call(ctx, c, api.GroupList, api.Empty{})
	if err != nil {
		return api.Group{}, err
	}
	for _, g := range all {
		if g.ID == ref || g.Name == ref {
			return g, nil
		}
	}
	return api.Group{}, notFound("group", ref)
}

// findNode resolves "group/node" or a bare node ID or name. A bare name must
// be unique.
func findNode(ctx context.Context, c *ipc.Client, ref string) (api.Node, error) {
	groups, err := ipc.Call(ctx, c, api.GroupList, api.Empty{})
	if err != nil {
		return api.Node{}, err
	}
	var hits []api.Node
	for _, g := range groups {
		nodes, err := ipc.Call(ctx, c, api.NodeList, api.ID{ID: g.ID})
		if err != nil {
			return api.Node{}, err
		}
		for _, n := range nodes {
			if n.ID == ref || n.Name == ref || g.Name+"/"+n.Name == ref || g.Name+"/"+n.ID == ref {
				hits = append(hits, n)
			}
		}
	}
	switch len(hits) {
	case 0:
		return api.Node{}, notFound("node", ref)
	case 1:
		return hits[0], nil
	}
	return api.Node{}, fmt.Errorf("%q matches %d nodes; use the node ID", ref, len(hits))
}

func groupCmd() *cobra.Command {
	c := &cobra.Command{Use: "group", Short: "Manage node groups and subscriptions"}
	list := &cobra.Command{Use: "list", Short: "List groups", Args: args(0),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, _ []string) error {
			all, err := ipc.Call(ctx, c, api.GroupList, api.Empty{})
			if err != nil {
				return err
			}
			return show(all, func(w io.Writer) {
				rows := [][]string{{"ID", "NAME", "NODES", "TYPE", "UPDATED", ""}}
				for _, g := range all {
					typ, at := "manual", ""
					if g.URL != "" {
						typ = "subscription"
						if !g.UpdatedAt.IsZero() {
							at = g.UpdatedAt.Local().Format(time.DateTime)
						}
					}
					rows = append(rows, []string{g.ID, g.Name, fmt.Sprint(g.Count), typ, at, firstLine(g.LastError)})
				}
				table(w, rows)
			})
		})}
	var url string
	add := &cobra.Command{Use: "add <name>", Short: "Create a group; with --url a read-only subscription", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			g, err := ipc.Call(ctx, c, api.GroupSave, api.Group{Name: a[0], URL: url})
			if err != nil {
				return err
			}
			if url != "" {
				if g, err = ipc.Call(ctx, c, api.GroupRefresh, api.ID{ID: g.ID}); err != nil {
					return err
				}
			}
			return show(g, func(w io.Writer) { fmt.Fprintln(w, g.ID) })
		})}
	add.Flags().StringVar(&url, "url", "", "subscription URL")
	rename := &cobra.Command{Use: "rename <group> <name>", Short: "Rename a group", Args: args(2),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			g, err := findGroup(ctx, c, a[0])
			if err != nil {
				return err
			}
			g.Name = a[1]
			if _, err := ipc.Call(ctx, c, api.GroupSave, g); err != nil {
				return err
			}
			return done(T("Done."))
		})}
	rm := &cobra.Command{Use: "remove <group>", Aliases: []string{"rm"}, Short: "Delete a group and its nodes", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			g, err := findGroup(ctx, c, a[0])
			if err != nil {
				return err
			}
			if _, err := ipc.Call(ctx, c, api.GroupDelete, api.ID{ID: g.ID}); err != nil {
				return err
			}
			return done(T("Done."))
		})}
	refresh := &cobra.Command{Use: "refresh [group]", Short: "Update one or all subscriptions", Args: ranged(0, 1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			groups, err := ipc.Call(ctx, c, api.GroupList, api.Empty{})
			if err != nil {
				return err
			}
			if len(a) == 1 {
				g, err := findGroup(ctx, c, a[0])
				if err != nil {
					return err
				}
				groups = []api.Group{g}
			}
			out := []api.Group{}
			var last error
			for _, g := range groups {
				if g.URL == "" && len(a) == 0 {
					continue
				}
				r, err := ipc.Call(ctx, c, api.GroupRefresh, api.ID{ID: g.ID})
				if err != nil {
					last = err
					if len(groups) > 1 {
						fmt.Fprintf(os.Stderr, "%s: %s\n", g.Name, Err(err))
					}
					continue
				}
				out = append(out, r)
			}
			if err := show(out, func(w io.Writer) {
				for _, g := range out {
					fmt.Fprintf(w, "%s: %d\n", g.Name, g.Count)
				}
			}); err != nil {
				return err
			}
			return last
		})}
	c.AddCommand(list, add, rename, rm, refresh)
	return c
}

func nodeCmd() *cobra.Command {
	c := &cobra.Command{Use: "node", Short: "Manage nodes"}
	list := &cobra.Command{Use: "list [group]", Short: "List nodes", Args: ranged(0, 1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			groups, err := ipc.Call(ctx, c, api.GroupList, api.Empty{})
			if err != nil {
				return err
			}
			if len(a) == 1 {
				g, err := findGroup(ctx, c, a[0])
				if err != nil {
					return err
				}
				groups = []api.Group{g}
			}
			all := []api.Node{}
			rows := [][]string{{"ID", "GROUP", "NAME", "PROTOCOL", "ADDRESS"}}
			for _, g := range groups {
				nodes, err := ipc.Call(ctx, c, api.NodeList, api.ID{ID: g.ID})
				if err != nil {
					return err
				}
				for _, n := range nodes {
					all = append(all, n)
					rows = append(rows, []string{n.ID, g.Name, n.Name, xconf.Get(n.Outbound, "protocol").String(),
						xconf.Get(n.Outbound, "settings.address").String() + ":" + xconf.Get(n.Outbound, "settings.port").String()})
				}
			}
			return show(all, func(w io.Writer) { table(w, rows) })
		})}
	add := &cobra.Command{Use: "add <group> <link...|->", Short: "Add nodes from share links or JSON", Args: ranged(2, -1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			g, err := findGroup(ctx, c, a[0])
			if err != nil {
				return err
			}
			text := strings.Join(a[1:], "\n")
			if text == "-" {
				b, err := io.ReadAll(os.Stdin)
				if err != nil {
					return err
				}
				text = string(b)
			}
			res, err := ipc.Call(ctx, c, api.NodeAdd, api.AddNodes{GroupID: g.ID, Text: text})
			if err != nil {
				return err
			}
			for _, e := range res.Errors {
				fmt.Fprintln(os.Stderr, T("Warning: %s", e))
			}
			return show(res, func(w io.Writer) {
				for _, n := range res.Added {
					fmt.Fprintln(w, n.ID, n.Name)
				}
			})
		})}
	rm := &cobra.Command{Use: "remove <node>", Aliases: []string{"rm"}, Short: "Delete a node", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			n, err := findNode(ctx, c, a[0])
			if err != nil {
				return err
			}
			if _, err := ipc.Call(ctx, c, api.NodeDelete, api.NodeRef{GroupID: n.GroupID, IDs: []string{n.ID}}); err != nil {
				return err
			}
			return done(T("Done."))
		})}
	get := &cobra.Command{Use: "show <node>", Short: "Print a node's outbound JSON", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			n, err := findNode(ctx, c, a[0])
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(xconf.Pretty(n.Outbound))
			return err
		})}
	link := &cobra.Command{Use: "link <node>", Short: "Print a node's share link", Args: args(1),
		RunE: withClient(func(ctx context.Context, c *ipc.Client, a []string) error {
			n, err := findNode(ctx, c, a[0])
			if err != nil {
				return err
			}
			l, err := xconf.BuildLink(n.Name, n.Outbound)
			if err != nil {
				return err
			}
			return show(map[string]string{"link": l}, func(w io.Writer) { fmt.Fprintln(w, l) })
		})}
	c.AddCommand(list, add, rm, get, link)
	return c
}
