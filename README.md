# xTUIConsole

English | [简体中文](README.zh-CN.md)

A control panel for xray processes on servers and clients. It is a single program, `xtui`, used in three ways:

| Use | Command | Description |
| --- | --- | --- |
| TUI configurator | `xtui` | Interactive configuration |
| CLI configurator | `xtui <command>` | For scripts and agents |
| Service | `xtui serve` | Manages the xray processes; started by the system service |

The configurators talk to the service over a named pipe (Windows) or a Unix socket (Linux, macOS).

## Building

Requires Go 1.27 or later.

```
go build -o xtui.exe .                      # Windows
GOOS=linux GOARCH=amd64 go build -o xtui .  # cross-compile for Linux
```

xray is not included. It is looked up in this order: the path in the settings, the directory of xtui, PATH, common install locations.
New configs use xray's current flat outbound format. Tested with xray 26.2.6 and 26.12.22.

## Getting started

Run `xtui`. On Windows you can also double-click `xtui.exe`. If the system service is not installed, you can choose between:

- **Direct run**: installs nothing; all xray processes stop when you quit. Data is kept in `xtuiconsole` under your user config directory.
- **Install as system service**: you do not need to start xtui as administrator. It asks for the rights itself (a UAC prompt on Windows,
  sudo on Linux and macOS), then installs the service and opens the configurator with those rights. On Windows this continues in a new window.
  If you decline, nothing changes. The program is copied to `Program Files\xTUIConsole` or `/usr/local/bin`,
  and the first installation takes over the data of your direct runs.

Once the service is installed, opening `xtui` without elevated rights offers "Continue as administrator", because only administrators can configure the service.

The interface is in English by default. Press `l` on the start page, or use the settings tab, to switch to Chinese. Press `?` on any page to see its keys.

## Which changes need an xray restart

When you save, the service compares the new config with the running one:

| Applied live through the gRPC API | Needs a restart |
| --- | --- |
| Adding, removing and editing inbounds | Log, DNS, policy and other top-level settings |
| Adding, removing and editing outbounds, including proxy chains | Making a different outbound the default (first) one |
| Routing rules and balancers | The routing `domainStrategy` |
| | TUN inbounds |

If a restart is needed, you are asked to restart now, undo the changes, or restart later.

- If a live update fails half way, the previous state is restored and you are asked whether to restart.
- If xray does not come up with the new config, the old one is restored, so a bad change does not take the server offline.
- Inbounds and outbounds are addressed by tag. Entries without a tag are given one automatically.

## CLI

```
xtui profile create home --template client
xtui group add sub --url https://example.com/sub
xtui outbound add home --node "sub/node name"
xtui outbound chain home node-a node-b            # node-a connects through node-b
xtui rule add home --domain geosite:cn --to direct --at 1
xtui profile start home

xtui profile create srv --template server
xtui inbound add srv --node "sub/node name" --listen 0.0.0.0 --port 443 --tag main
xtui inbound proxy-protocol srv main on
xtui profile links srv --qr
```

Add `--json` for machine-readable output. Every command that changes a config accepts `--restart`, `--later` and `--check` (only report what would happen).

| Exit code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Error |
| 2 | Usage error |
| 3 | Not saved: the change needs an xray restart; repeat with `--restart` or `--later` |
| 4 | The service is not running |

## Security

Anyone who can connect to the service can run programs with its rights. The system service therefore only accepts administrators (root),
and only they can read its data directory, which contains private keys. A direct run only accepts the current user.

## Testing

```
go test ./...
```

Set `XTUI_TEST_XRAY` to the path of one or more xray executables, separated by the system's path separator,
to also run tests with real traffic and to have xray validate every config combination the forms can produce.

## Code layout

| Directory | Contents |
| --- | --- |
| `internal/xconf` | Config handling: migration of old formats, share links, keys, live-update diff |
| `internal/engine` | The service: storage, xray processes, live updates, subscriptions |
| `internal/api`, `internal/ipc` | Message definitions and transport |
| `internal/platform` | Paths, permissions, system service |
| `internal/tui`, `internal/cli` | The two configurators |
| `internal/i18n` | English and Chinese text |

## License

[MIT](LICENSE). xray is a separate program under its own license (MPL-2.0); xTUIConsole runs it but does not contain any of its code.
