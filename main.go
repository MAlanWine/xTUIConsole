// Command xtui is a control panel for xray: an interactive configurator, a
// scriptable one, and the service that both of them talk to.
package main

import (
	"os"

	"xtuiconsole/internal/cli"
)

func main() { os.Exit(cli.Main()) }
