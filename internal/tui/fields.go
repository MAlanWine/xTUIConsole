package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

const (
	ss  = "streamSettings."
	tls = ss + "tlsSettings."
	rea = ss + "realitySettings."
	opt = ss + "sockopt."
)

var (
	inProtocols  = []string{"vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http", "dokodemo-door"}
	outProtocols = []string{"vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http", "freedom", "blackhole", "dns"}
	ssMethods    = []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305", "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305"}
	fingerprints = []string{"", "chrome", "firefox", "safari", "ios", "android", "edge", "random", "randomized"}
	strategies   = []string{"", "UseIP", "UseIPv4", "UseIPv6", "UseIPv4v6", "UseIPv6v4", "ForceIP", "ForceIPv4", "ForceIPv6"}
	flows        = []string{"", "xtls-rprx-vision"}
)

// with adds the current value to the options if it is an unusual one, so that
// a form never hides or alters what it does not know.
func with(opts []string, cur string) []string {
	if slices.Contains(opts, cur) {
		return opts
	}
	return append(slices.Clone(opts), cur)
}

func defaultSettings(proto string, inbound bool) xconf.Obj {
	o := xconf.Obj{}
	if !inbound {
		if !xconf.IsProxy(proto) {
			return o
		}
		if proto == "hysteria" {
			o = o.Set("version", 2)
		}
		o = o.Set("address", "").Set("port", 443)
		switch proto {
		case "vless":
			o = o.Set("id", "").Set("encryption", "none")
		case "vmess":
			o = o.Set("id", "").Set("security", "auto")
		case "trojan":
			o = o.Set("password", "")
		case "shadowsocks":
			o = o.Set("method", ssMethods[0]).Set("password", "")
		}
		return o
	}
	user := func(k, v string) []xconf.Obj { return []xconf.Obj{xconf.Obj{}.Set(k, v)} }
	switch proto {
	case "vless":
		return o.Set("clients", user("id", xconf.NewUUID())).Set("decryption", "none")
	case "vmess":
		return o.Set("clients", user("id", xconf.NewUUID()))
	case "trojan":
		return o.Set("clients", user("password", xconf.NewPassword()))
	case "shadowsocks":
		return o.Set("method", ssMethods[0]).Set("password", xconf.NewSSPassword(ssMethods[0])).Set("network", "tcp,udp")
	case "hysteria":
		return o.Set("version", 2).Set("clients", user("auth", xconf.NewPassword()))
	case "socks":
		return o.Set("udp", true)
	case "dokodemo-door":
		return o.Set("address", "").Set("port", 0).Set("network", "tcp")
	}
	return o
}

func setProtocol(inbound bool) func([]byte, string) []byte {
	return func(doc []byte, v string) []byte {
		if v == xconf.Get(doc, "protocol").String() {
			return doc
		}
		doc = xconf.Set(doc, "protocol", v)
		doc = xconf.Set(doc, "settings", defaultSettings(v, inbound))
		if v == "hysteria" {
			return setNetwork(inbound)(doc, "hysteria")
		}
		if xconf.Network(doc) == "hysteria" {
			return setNetwork(inbound)(doc, "raw")
		}
		return doc
	}
}

var transportKeys = []string{"rawSettings", "tcpSettings", "xhttpSettings", "splithttpSettings", "wsSettings", "httpupgradeSettings",
	"grpcSettings", "kcpSettings", "hysteriaSettings", "masqueSettings", "xdriveSettings"}

func setNetwork(inbound bool) func([]byte, string) []byte {
	return func(doc []byte, v string) []byte {
		if v == xconf.Network(doc) {
			return doc
		}
		for _, k := range append([]string{"method"}, transportKeys...) {
			doc = xconf.Del(doc, ss+k)
		}
		doc = xconf.Set(doc, ss+"network", v)
		switch v {
		case "xhttp", "ws", "httpupgrade":
			doc = xconf.Set(doc, ss+v+"Settings.path", "/")
		case "hysteria":
			doc = xconf.Set(doc, ss+"hysteriaSettings", xconf.Obj{}.Set("version", 2))
			return setSecurity(inbound)(doc, "tls")
		}
		if !slices.Contains(securities(v), security(doc)) {
			doc = setSecurity(inbound)(doc, "none")
		}
		return doc
	}
}

func security(doc []byte) string {
	if s := xconf.Get(doc, ss+"security").String(); s != "" {
		return s
	}
	return "none"
}

func securities(network string) []string {
	switch network {
	case "raw", "xhttp", "grpc":
		return []string{"none", "tls", "reality"}
	case "hysteria":
		return []string{"tls"}
	case "mkcp":
		return []string{"none"}
	}
	return []string{"none", "tls"}
}

func setSecurity(inbound bool) func([]byte, string) []byte {
	return func(doc []byte, v string) []byte {
		if v == security(doc) {
			return doc
		}
		doc = xconf.Del(xconf.Del(doc, ss+"tlsSettings"), ss+"realitySettings")
		doc = xconf.Set(doc, ss+"security", v)
		o := xconf.Obj{}
		switch {
		case v == "reality" && inbound:
			priv, _ := xconf.NewX25519()
			doc = xconf.Set(doc, ss+"realitySettings", o.Set("target", "").Set("serverNames", []string{}).
				Set("privateKey", priv).Set("shortIds", []string{xconf.NewShortID()}))
		case v == "reality":
			doc = xconf.Set(doc, ss+"realitySettings", o.Set("serverName", "").Set("fingerprint", "chrome").Set("publicKey", ""))
		case v == "tls" && inbound:
			doc = xconf.Set(doc, ss+"tlsSettings", o.Set("certificates", []xconf.Obj{o.Set("certificateFile", "").Set("keyFile", "")}))
		case v == "tls":
			doc = xconf.Set(doc, ss+"tlsSettings", o.Set("serverName", "").Set("fingerprint", "chrome"))
		}
		return doc
	}
}

// streamFields covers transport and security, for both directions.
func streamFields(doc []byte, inbound bool) []field {
	network, sec := xconf.Network(doc), security(doc)
	nets := []string{"raw", "xhttp", "ws", "httpupgrade", "grpc", "mkcp"}
	if xconf.Get(doc, "protocol").String() == "hysteria" {
		nets = []string{"hysteria"}
	}
	nets = with(nets, network)
	names := slices.Clone(nets)
	names[0] = strings.Replace(names[0], "raw", "raw (tcp)", 1)
	fs := []field{
		{kind: kHead, label: T("Transport")},
		{kind: kChoice, label: T("Transport"), opts: nets, names: names, get: xconf.Network, set: setNetwork(inbound)},
	}
	switch network {
	case "xhttp", "ws", "httpupgrade":
		p := ss + network + "Settings."
		fs = append(fs, field{label: T("Path"), path: p + "path"}, field{label: "Host", path: p + "host", empty: T("(any)")})
		if network == "xhttp" {
			fs = append(fs, field{kind: kChoice, label: T("Mode"), path: p + "mode", opts: with([]string{"", "auto", "packet-up", "stream-up", "stream-one"}, xconf.Get(doc, p+"mode").String())})
		}
	case "grpc":
		fs = append(fs, field{label: T("Service name"), path: ss + "grpcSettings.serviceName"},
			field{kind: kToggle, label: T("Multi mode"), path: ss + "grpcSettings.multiMode"})
	case "hysteria":
		if !inbound {
			fs = append(fs, field{label: T("Password"), path: ss + "hysteriaSettings.auth"})
		}
	}
	fs = append(fs, field{kind: kChoice, label: T("Security"), opts: with(securities(network), sec), get: security, set: setSecurity(inbound)})
	switch {
	case sec == "tls" && inbound:
		fs = append(fs,
			field{label: T("Certificate file"), path: tls + "certificates.0.certificateFile", help: T("PEM file on the machine that runs the service.")},
			field{label: T("Key file"), path: tls + "certificates.0.keyFile"},
			field{label: T("Server name"), path: tls + "serverName", help: T("Used for share links. When empty, the name in the certificate is used."), empty: T("(from certificate)")},
			field{kind: kStrs, label: "ALPN", path: tls + "alpn"})
	case sec == "tls":
		fs = append(fs, field{label: T("Server name"), path: tls + "serverName", empty: T("(server address)")},
			field{kind: kChoice, label: T("Fingerprint"), path: tls + "fingerprint", opts: with(fingerprints, xconf.Get(doc, tls+"fingerprint").String())},
			field{kind: kStrs, label: "ALPN", path: tls + "alpn"},
			field{label: T("Pinned certificate SHA256"), path: tls + "pinnedPeerCertSha256", help: T("Accepts exactly this certificate, for example a self-signed one.")})
	case sec == "reality" && inbound:
		fs = append(fs,
			field{label: T("Target"), path: rea + "target", alts: []string{rea + "dest"}, help: T("Real website that unauthenticated visitors are forwarded to, e.g. www.example.com:443."), empty: "www.example.com:443"},
			field{kind: kStrs, label: T("Server names"), path: rea + "serverNames", help: T("Names served by the target's certificate.")},
			field{label: T("Private key"), path: rea + "privateKey", gen: func([]byte) string { k, _ := xconf.NewX25519(); return k }},
			field{kind: kInfo, label: T("Public key"), get: func(d []byte) string {
				p, err := xconf.X25519Public(xconf.Get(d, rea+"privateKey").String())
				if err != nil {
					return T("(invalid private key)")
				}
				return p
			}, help: T("Derived from the private key; clients need it. Share links contain it.")},
			field{kind: kStrs, label: "Short IDs", path: rea + "shortIds", gen: func([]byte) string { return xconf.NewShortID() }},
			field{kind: kChoice, label: T("PROXY protocol to target"), path: rea + "xver", opts: []string{"", "1", "2"}, names: []string{T("off"), "v1", "v2"}, set: numChoice(rea + "xver")})
	case sec == "reality":
		fs = append(fs, field{label: T("Server name"), path: rea + "serverName"},
			field{label: T("Public key"), path: rea + "publicKey", alts: []string{rea + "password"}},
			field{label: "Short ID", path: rea + "shortId"},
			field{kind: kChoice, label: T("Fingerprint"), path: rea + "fingerprint", opts: with(fingerprints[1:], xconf.Get(doc, rea+"fingerprint").String())},
			field{label: "Spider X", path: rea + "spiderX", empty: "/"})
	}
	return fs
}

// numChoice stores the numeric options of a choice; "" and "0" mean unset.
func numChoice(path string) func([]byte, string) []byte {
	f := field{kind: kNumber, path: path}
	return func(doc []byte, v string) []byte {
		if v == "0" {
			v = ""
		}
		return f.store(doc, v)
	}
}

// userKey finds which spelling of the user list a config uses.
func userKey(doc []byte, names ...string) string {
	for _, n := range names {
		if xconf.Get(doc, "settings."+n).Exists() {
			return "settings." + n
		}
	}
	return "settings." + names[0]
}

func gen(f func() string) func([]byte) string { return func([]byte) string { return f() } }

func (a *app) usersField(f *form, path, proto, method string) field {
	key := map[string]string{"vless": "id", "vmess": "id", "trojan": "password", "shadowsocks": "password", "hysteria": "auth", "socks": "pass", "http": "pass"}[proto]
	fresh := func() []byte {
		switch proto {
		case "vless":
			// New users most likely want the same flow as the existing ones.
			flow := xconf.Get(f.doc, path+".0.flow").String()
			return xconf.JSON(xconf.Obj{}.Set("id", xconf.NewUUID()).Set("email", "").Opt("flow", flow))
		case "vmess":
			return xconf.JSON(xconf.Obj{}.Set("id", xconf.NewUUID()).Set("email", ""))
		case "socks", "http":
			return xconf.JSON(xconf.Obj{}.Set("user", "").Set("pass", xconf.NewPassword()))
		case "shadowsocks":
			return xconf.JSON(xconf.Obj{}.Set("password", xconf.NewSSPassword(method)).Set("email", ""))
		}
		return xconf.JSON(xconf.Obj{}.Set(key, xconf.NewPassword()).Set("email", ""))
	}
	fields := func(it []byte) []field {
		fs := []field{{label: T("Name (email)"), path: "email", help: T("Identifies the user in routing rules, logs and share links.")}}
		switch proto {
		case "vless":
			return append(fs, field{label: "UUID", path: "id", gen: gen(xconf.NewUUID)},
				field{kind: kChoice, label: "Flow", path: "flow", opts: with(flows, xconf.Get(it, "flow").String()), help: T("Vision needs the raw transport with TLS or REALITY.")})
		case "vmess":
			return append(fs, field{label: "UUID", path: "id", gen: gen(xconf.NewUUID)})
		case "socks", "http":
			return []field{{label: T("User name"), path: "user"}, {label: T("Password"), path: "pass", gen: gen(xconf.NewPassword)}}
		case "shadowsocks":
			fs = append(fs, field{label: T("Password"), path: "password", gen: func([]byte) string { return xconf.NewSSPassword(method) }})
			if !strings.HasPrefix(method, "2022-") {
				fs = append(fs, field{kind: kChoice, label: T("Method"), path: "method", opts: with(ssMethods[3:], xconf.Get(it, "method").String())})
			}
			return fs
		}
		return append(fs, field{label: T("Password"), path: key, gen: gen(xconf.NewPassword)})
	}
	return field{kind: kOpen, label: T("Users"),
		get: func(d []byte) string { return fmt.Sprint(len(xconf.Get(d, path).Array())) },
		open: func() tea.Cmd {
			return a.push(&items{a: a, title: T("Users"),
				get: func() [][]byte { return xconf.Items(f.doc, path) },
				put: func(l [][]byte) {
					if len(l) == 0 {
						f.doc = xconf.Del(f.doc, path)
						return
					}
					f.doc = xconf.SetItems(f.doc, path, l)
				},
				label: func(it []byte) string {
					name := xconf.Get(it, "email").String()
					if name == "" {
						name = xconf.Get(it, "user").String()
					}
					return fit(name, 28) + "  " + xconf.Get(it, key).String()
				},
				fields: fields, fresh: fresh})
		}}
}

func (a *app) inboundForm(title string, doc []byte, done func([]byte) tea.Cmd) *form {
	f := a.edit(title, doc, nil, done)
	f.fields = func(doc []byte) []field {
		proto := xconf.Get(doc, "protocol").String()
		fs := []field{
			{label: T("Tag"), path: "tag", help: T("Unique name, used by routing rules.")},
			{kind: kChoice, label: T("Protocol"), path: "protocol", opts: with(inProtocols, proto), set: setProtocol(true)},
			{label: T("Listen address"), path: "listen", help: T("0.0.0.0 for all IPv4 addresses, :: for all addresses, 127.0.0.1 for this machine only, or an absolute path for a Unix socket."), empty: "0.0.0.0"},
			{kind: kNumber, label: T("Port"), path: "port", help: T("A port, or a list such as 443,8000-8100.")},
		}
		if proto != "tun" && proto != "wireguard" && proto != "hysteria" && xconf.Network(doc) != "mkcp" {
			fs = append(fs, field{kind: kToggle, label: T("Accept PROXY protocol"), path: opt + "acceptProxyProtocol",
				help: T("Reads the real client address from a PROXY protocol header sent by a load balancer such as HAProxy or nginx. Connections without the header are then refused.")})
		}
		fs = append(fs, field{kind: kHead, label: T("Protocol settings")})
		switch proto {
		case "vless":
			fs = append(fs, a.usersField(f, userKey(doc, "clients", "users"), proto, ""),
				field{label: "Decryption", path: "settings.decryption", gen: gen(xconf.NewVLESSDecryption), help: T("\"none\", or VLESS Encryption keys. Share links contain the matching client value.")})
		case "vmess", "trojan", "hysteria":
			fs = append(fs, a.usersField(f, userKey(doc, "clients", "users"), proto, ""))
		case "shadowsocks":
			m := xconf.Get(doc, "settings.method").String()
			fs = append(fs, field{kind: kChoice, label: T("Method"), path: "settings.method", opts: with(ssMethods, m), set: func(d []byte, v string) []byte {
				// Key lengths differ between methods.
				return xconf.Set(xconf.Set(d, "settings.method", v), "settings.password", xconf.NewSSPassword(v))
			}, help: T("Changing the method generates a new password of the right length.")},
				field{label: T("Password"), path: "settings.password", gen: func([]byte) string { return xconf.NewSSPassword(m) }},
				a.usersField(f, userKey(doc, "clients", "users"), proto, m),
				field{kind: kChoice, label: T("Network"), path: "settings.network", opts: with([]string{"", "tcp", "udp", "tcp,udp"}, xconf.Get(doc, "settings.network").String())})
		case "socks":
			fs = append(fs, field{kind: kChoice, label: T("Authentication"), path: "settings.auth", opts: []string{"", "password"}, names: []string{T("none"), T("password")}},
				a.usersField(f, userKey(doc, "accounts", "users"), proto, ""), field{kind: kToggle, label: "UDP", path: "settings.udp"})
		case "http":
			fs = append(fs, a.usersField(f, userKey(doc, "accounts", "users"), proto, ""))
		case "dokodemo-door", "tunnel":
			fs = append(fs, field{label: T("Target address"), path: "settings.address"}, field{kind: kNumber, label: T("Target port"), path: "settings.port"},
				field{kind: kChoice, label: T("Network"), path: "settings.network", opts: with([]string{"", "tcp", "udp", "tcp,udp"}, xconf.Get(doc, "settings.network").String())},
				field{kind: kToggle, label: T("Follow redirect"), path: "settings.followRedirect", help: T("For transparent proxying with iptables or nftables.")})
		default:
			fs = append(fs, field{kind: kInfo, label: T("Settings"), get: func([]byte) string { return T("edit as JSON") }})
		}
		if slices.Contains([]string{"vless", "vmess", "trojan", "shadowsocks", "hysteria"}, proto) {
			fs = append(fs, streamFields(doc, true)...)
		}
		return append(fs, field{kind: kHead, label: T("Sniffing")},
			field{kind: kToggle, label: T("Sniffing"), path: "sniffing.enabled", help: T("Detects the requested domain so that domain rules work.")},
			field{kind: kMulti, label: T("Protocols"), path: "sniffing.destOverride", opts: []string{"http", "tls", "quic", "fakedns"}},
			field{kind: kToggle, label: T("Only for routing"), path: "sniffing.routeOnly", help: T("Use the detected domain for routing, but connect to the original address.")})
	}
	return f
}

// outboundForm edits an outbound of cfg, or a library node when cfg is nil.
func (a *app) outboundForm(title string, doc, cfg []byte, done func([]byte) tea.Cmd) *form {
	self := xconf.Get(doc, "tag").String()
	var via []string
	for _, t := range xconf.Tags(cfg, "outbounds") {
		// Offer only outbounds that do not lead back here.
		if chain, _ := xconf.Chain(cfg, t); t != self && !slices.Contains(chain, self) {
			via = append(via, t)
		}
	}
	f := a.edit(title, doc, nil, done)
	f.fields = func(doc []byte) []field {
		proto := xconf.Get(doc, "protocol").String()
		name := field{label: T("Tag"), path: "tag", help: T("Unique name, used by routing rules.")}
		protos := outProtocols
		if cfg == nil {
			name = field{label: T("Name"), path: "tag"}
			protos = outProtocols[:7]
		}
		fs := []field{name, {kind: kChoice, label: T("Protocol"), path: "protocol", opts: with(protos, proto), set: setProtocol(false)}}
		if cfg != nil && proto != "blackhole" {
			cur := xconf.Get(doc, opt+"dialerProxy").String()
			fs = append(fs, field{kind: kChoice, label: T("Chain through"), path: opt + "dialerProxy", opts: with(append([]string{""}, via...), cur),
				help: T("Proxy chain: this outbound's connections are made through the selected outbound, which may be chained itself.")})
		}
		fs = append(fs, field{kind: kHead, label: T("Protocol settings")})
		if xconf.IsProxy(proto) && proto != "wireguard" && proto != "masque" {
			fs = append(fs, field{label: T("Server address"), path: "settings.address"}, field{kind: kNumber, label: T("Server port"), path: "settings.port"})
		}
		get := func(p string) string { return xconf.Get(doc, p).String() }
		switch proto {
		case "vless":
			fs = append(fs, field{label: "UUID", path: "settings.id", gen: gen(xconf.NewUUID)},
				field{kind: kChoice, label: "Flow", path: "settings.flow", opts: with(append(slices.Clone(flows), "xtls-rprx-vision-udp443"), get("settings.flow")), help: T("Vision needs the raw transport with TLS or REALITY.")},
				field{label: "Encryption", path: "settings.encryption", help: T("\"none\", or the VLESS Encryption string of the server.")})
		case "vmess":
			fs = append(fs, field{label: "UUID", path: "settings.id", gen: gen(xconf.NewUUID)},
				field{kind: kChoice, label: T("Method"), path: "settings.security", opts: with([]string{"auto", "aes-128-gcm", "chacha20-poly1305"}, get("settings.security"))})
		case "trojan":
			fs = append(fs, field{label: T("Password"), path: "settings.password"})
		case "shadowsocks":
			fs = append(fs, field{kind: kChoice, label: T("Method"), path: "settings.method", opts: with(ssMethods, get("settings.method"))}, field{label: T("Password"), path: "settings.password"})
		case "socks", "http":
			fs = append(fs, field{label: T("User name"), path: "settings.user"}, field{label: T("Password"), path: "settings.pass"})
		case "freedom":
			fs = append(fs,
				field{kind: kChoice, label: T("Domain strategy"), path: opt + "domainStrategy", alts: []string{"settings.domainStrategy", "settings.targetStrategy", "targetStrategy"}, opts: with(strategies, get(opt+"domainStrategy")), help: T("How target domains are resolved before connecting.")},
				field{label: T("Redirect to"), path: "settings.redirect", help: T("Send all traffic to this address:port instead of the requested one.")},
				field{kind: kChoice, label: T("Send PROXY protocol"), path: "settings.proxyProtocol", opts: []string{"", "1", "2"}, names: []string{T("off"), "v1", "v2"}, set: numChoice("settings.proxyProtocol"), help: T("Tells the target the original client address.")},
				field{kind: kToggle, label: T("Allow private targets"), help: T("Recent xray versions refuse to forward proxied clients to private addresses such as 192.168.0.0/16. Turn this on to give them access to the local network."),
					get: func(d []byte) string {
						return fmt.Sprint(xconf.Equal([]byte(xconf.Get(d, "settings.firewall").Raw), []byte(`[{"action":"allow"}]`)))
					},
					set: func(d []byte, v string) []byte {
						if v == "true" {
							return xconf.Set(d, "settings.firewall", []xconf.Obj{xconf.Obj{}.Set("action", "allow")})
						}
						return xconf.Del(d, "settings.firewall")
					}})
		case "blackhole":
			fs = append(fs, field{kind: kChoice, label: T("Response"), path: "settings.response.type", opts: []string{"", "http"}, names: []string{T("close silently"), "HTTP 403"}})
		case "hysteria", "dns":
		default:
			fs = append(fs, field{kind: kInfo, label: T("Settings"), get: func([]byte) string { return T("edit as JSON") }})
		}
		if slices.Contains([]string{"vless", "vmess", "trojan", "shadowsocks", "hysteria", "socks", "http"}, proto) {
			fs = append(fs, streamFields(doc, false)...)
		}
		if cfg != nil && proto != "blackhole" {
			fs = append(fs, field{kind: kHead, label: T("Connection")},
				field{label: T("Send through"), path: "sendThrough", help: T("Local IP address used for outgoing connections.")},
				field{label: T("Network interface"), path: opt + "interface"})
		}
		return fs
	}
	return f
}

func ruleFields(cfg []byte) func([]byte) []field {
	inTags := xconf.Tags(cfg, "inbounds")
	var targets, names []string
	for _, t := range xconf.Tags(cfg, "outbounds") {
		targets, names = append(targets, "o:"+t), append(names, t)
	}
	for _, t := range xconf.Tags(cfg, "routing.balancers") {
		targets, names = append(targets, "b:"+t), append(names, T("balancer")+": "+t)
	}
	target := func(d []byte) string {
		if b := xconf.Get(d, "balancerTag").String(); b != "" {
			return "b:" + b
		}
		if o := xconf.Get(d, "outboundTag").String(); o != "" {
			return "o:" + o
		}
		return ""
	}
	return func(doc []byte) []field {
		opts, labels := targets, names
		if cur := target(doc); cur != "" && !slices.Contains(opts, cur) {
			opts, labels = append(slices.Clone(opts), cur), append(slices.Clone(labels), strings.TrimPrefix(strings.TrimPrefix(cur, "o:"), "b:"))
		}
		return []field{
			{label: T("Rule tag"), path: "ruleTag", empty: T("(optional)")},
			{kind: kChoice, label: T("Send to"), opts: opts, names: labels, empty: T("(choose)"), get: target, set: func(d []byte, v string) []byte {
				d = xconf.Del(xconf.Del(d, "balancerTag"), "outboundTag")
				if t, ok := strings.CutPrefix(v, "b:"); ok {
					return xconf.Set(d, "balancerTag", t)
				}
				return xconf.Set(d, "outboundTag", strings.TrimPrefix(v, "o:"))
			}},
			{kind: kHead, label: T("Conditions (all that are set must match)")},
			{kind: kMulti, label: T("From inbound"), path: "inboundTag", opts: inTags, empty: T("(any)")},
			{kind: kStrs, label: T("Domains"), path: "domain", alts: []string{"domains"}, help: T("domain:example.com matches subdomains too; full:, keyword:, regexp: and geosite:cn also work."), empty: T("(any)")},
			{kind: kStrs, label: T("Target IPs"), path: "ip", help: T("Addresses or ranges such as 10.0.0.0/8, geoip:cn, geoip:private."), empty: T("(any)")},
			{kind: kNumber, label: T("Target port"), path: "port", help: T("A port, or a list such as 443,8000-8100."), empty: T("(any)")},
			{kind: kChoice, label: T("Network"), path: "network", opts: with([]string{"", "tcp", "udp", "tcp,udp"}, xconf.Get(doc, "network").String()), names: []string{T("(any)")}},
			{kind: kMulti, label: T("Sniffed protocol"), path: "protocol", opts: []string{"http", "tls", "quic", "bittorrent"}, help: T("Needs sniffing to be enabled on the inbound."), empty: T("(any)")},
			{kind: kStrs, label: T("Source IPs"), path: "source", alts: []string{"sourceIP"}, empty: T("(any)")},
			{kind: kNumber, label: T("Source port"), path: "sourcePort", empty: T("(any)")},
			{kind: kStrs, label: T("Users"), path: "user", help: T("User names (emails) of the inbound."), empty: T("(any)")},
		}
	}
}

func balancerFields(cfg []byte) func([]byte) []field {
	return func(doc []byte) []field {
		return []field{
			{label: T("Tag"), path: "tag"},
			{kind: kStrs, label: T("Outbound tag prefixes"), path: "selector", help: T("Every outbound whose tag starts with one of these takes part.")},
			{kind: kChoice, label: T("Strategy"), path: "strategy.type", opts: with([]string{"", "random", "roundRobin", "leastPing", "leastLoad"}, xconf.Get(doc, "strategy.type").String()),
				help: T("leastPing and leastLoad also need an \"observatory\" or \"burstObservatory\" section; add it in the JSON view.")},
			{kind: kChoice, label: T("Fallback"), path: "fallbackTag", opts: with(append([]string{""}, xconf.Tags(cfg, "outbounds")...), xconf.Get(doc, "fallbackTag").String())},
		}
	}
}

func generalFields(doc []byte) []field {
	fs := []field{
		{kind: kHead, label: T("Log")},
		{kind: kChoice, label: T("Log level"), path: "log.loglevel", alts: []string{"log.logLevel"}, opts: with([]string{"", "debug", "info", "warning", "error", "none"}, "")},
		{label: T("Access log file"), path: "log.access", empty: T("(standard output)"), help: T("\"none\" turns the access log off.")},
		{kind: kHead, label: "DNS"},
	}
	plain := true
	for _, s := range xconf.Get(doc, "dns.servers").Array() {
		plain = plain && !s.IsObject()
	}
	if plain {
		fs = append(fs, field{kind: kStrs, label: T("DNS servers"), path: "dns.servers", help: T("For example 1.1.1.1, https://1.1.1.1/dns-query or localhost."), empty: T("(system)")})
	} else {
		fs = append(fs, field{kind: kInfo, label: T("DNS servers"), get: func([]byte) string { return T("edit as JSON") }})
	}
	return append(fs,
		field{kind: kChoice, label: T("Query strategy"), path: "dns.queryStrategy", opts: with([]string{"", "UseIP", "UseIPv4", "UseIPv6", "UseSystem"}, xconf.Get(doc, "dns.queryStrategy").String())},
		field{kind: kHead, label: T("Routing")},
		field{kind: kChoice, label: T("Domain strategy"), path: "routing.domainStrategy", opts: with([]string{"", "AsIs", "IPIfNonMatch", "IPOnDemand"}, xconf.Get(doc, "routing.domainStrategy").String()),
			help: T("Whether domains are resolved to match IP rules: never, when no rule matched, or as soon as an IP rule is met.")})
}
