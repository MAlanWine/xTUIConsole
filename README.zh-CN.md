# xTUIConsole

[English](README.md) | 简体中文

管理服务器和客户机上 xray 进程的控制面板。一个程序 `xtui`，三种用法：

| 用法 | 命令 | 说明 |
| --- | --- | --- |
| TUI 配置器 | `xtui` | 交互式配置 |
| CLI 配置器 | `xtui <命令>` | 供脚本和 agent 使用 |
| 服务 | `xtui serve` | 管理 xray 进程，由系统服务启动 |

配置器通过命名管道（Windows）或 Unix 套接字（Linux、macOS）与服务通信。

## 构建

需要 Go 1.27 或更高版本。

```
go build -o xtui.exe .                      # Windows
GOOS=linux GOARCH=amd64 go build -o xtui .  # 交叉编译 Linux
```

本程序不包含 xray。它按以下顺序查找：设置中的路径 → 与 xtui 同目录 → PATH → 常见安装位置。
新配置使用 xray 目前的扁平 outbound 格式；已在 xray 26.2.6 和 26.12.22 上测试。

## 开始使用

运行 `xtui`，Windows 上也可以直接双击 `xtui.exe`。未安装系统服务时会让你选择：

- **直接运行**：不安装任何东西，退出后所有 xray 停止。数据在用户配置目录的 `xtuiconsole` 下。
- **安装为系统服务**：不需要事先以管理员身份运行，程序会自己请求权限（Windows 弹出 UAC，Linux、macOS 使用 sudo），
  并以管理员身份继续：安装服务，然后进入配置界面。Windows 上会换到一个新窗口。拒绝授权则一切保持原样。程序会复制到 `Program Files\xTUIConsole` 或 `/usr/local/bin`，
  首次安装时会带上直接运行时的数据。

服务安装后，普通权限打开 `xtui` 会提示“以管理员身份继续”，因为只有管理员能配置服务。

默认英文。启动页按 `l`，或在设置页切换中文。任何页面按 `?` 查看按键。

## 哪些修改不用重启 xray

保存时，服务会比较新配置和正在运行的配置：

| 通过 gRPC API 热更新 | 需要重启 |
| --- | --- |
| 入站的增删改 | 日志、DNS、策略等其他顶层设置 |
| 出站的增删改（含链式代理） | 默认（第一个）出站换成另一个 |
| 路由规则、负载均衡 | 路由的 `domainStrategy` |
| | TUN 入站 |

需要重启时会弹出确认：立即重启、撤销修改、稍后重启。

- 热更新中途失败会恢复原状，再询问是否重启。
- 新配置重启失败会自动恢复旧配置，不会让服务器失联。
- 入站、出站都通过标签寻址，没有标签的会自动补上。

## CLI

```
xtui profile create home --template client
xtui group add sub --url https://example.com/sub
xtui outbound add home --node "sub/节点名"
xtui outbound chain home 节点A 节点B              # A 的连接经由 B 建立
xtui rule add home --domain geosite:cn --to direct --at 1
xtui profile start home

xtui profile create srv --template server
xtui inbound add srv --node "sub/节点名" --listen 0.0.0.0 --port 443 --tag main
xtui inbound proxy-protocol srv main on
xtui profile links srv --qr
```

加 `--json` 得到机器可读的输出。修改配置的命令都支持 `--restart`、`--later` 和 `--check`（只查看影响）。

| 退出码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 错误 |
| 2 | 用法错误 |
| 3 | 未保存：需要重启 xray，请加 `--restart` 或 `--later` 重试 |
| 4 | 服务没有运行 |

## 安全

能连接服务的人就能以服务的身份运行程序，因此系统服务只接受管理员（root）连接，
数据目录也只有管理员可读，其中保存着私钥。直接运行模式只接受当前用户连接。

## 测试

```
go test ./...
```

设置 `XTUI_TEST_XRAY` 为一个或多个 xray 程序的路径（用系统的路径分隔符隔开），
会额外运行真实流量测试，并用 xray 校验表单能生成的所有配置组合。

## 代码结构

| 目录 | 内容 |
| --- | --- |
| `internal/xconf` | 配置处理：旧格式迁移、分享链接、密钥、热更新差分 |
| `internal/engine` | 服务：数据存储、xray 进程、热更新、订阅 |
| `internal/api`、`internal/ipc` | 消息定义与传输 |
| `internal/platform` | 路径、权限、系统服务 |
| `internal/tui`、`internal/cli` | 两种配置器 |
| `internal/i18n` | 中英文文案 |

## 许可证

[MIT](LICENSE)。xray 是独立的程序，使用自己的许可证（MPL-2.0）；本项目只调用它，不包含它的代码。
