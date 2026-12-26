package xconf

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

// Node is a named client outbound.
type Node struct {
	Name     string
	Outbound []byte
}

// ErrUnsupportedLink is returned for schemes this program does not know.
var ErrUnsupportedLink = errors.New("unsupported link")

// ParseLinks reads a subscription body or pasted text: share links (one per
// line, optionally base64 encoded as a whole), a single outbound object, or
// one or more full xray JSON configs. Lines that cannot be parsed are returned
// in errs so that one bad entry does not lose the others.
func ParseLinks(text string) (nodes []Node, errs []error) {
	text = strings.TrimSpace(strings.TrimPrefix(text, "\ufeff"))
	if text == "" {
		return nil, nil
	}
	if text[0] == '{' || text[0] == '[' {
		return parseJSONNodes([]byte(text))
	}
	if !strings.Contains(text, "://") {
		if dec, err := decodeB64(strings.Join(strings.Fields(text), "")); err == nil {
			text = strings.TrimSpace(string(dec))
		}
	}
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		n, err := ParseLink(line)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", clip(line, 40), err))
			continue
		}
		nodes = append(nodes, n)
	}
	return nodes, errs
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func parseJSONNodes(data []byte) (nodes []Node, errs []error) {
	data = StripComments(data)
	if !json.Valid(data) {
		return nil, []error{errors.New("invalid JSON")}
	}
	root := gjson.ParseBytes(data)
	list := []gjson.Result{root}
	if root.IsArray() {
		list = root.Array()
	}
	for _, c := range list {
		if c.Get("protocol").Exists() { // a bare outbound
			nodes = append(nodes, nodeFromOutbound(c, c.Get("tag").String()))
			continue
		}
		var proxies []gjson.Result
		for _, o := range c.Get("outbounds").Array() {
			if IsProxy(o.Get("protocol").String()) {
				proxies = append(proxies, o)
			}
		}
		if len(proxies) == 0 {
			errs = append(errs, errors.New("JSON entry contains no proxy outbound"))
		}
		for _, o := range proxies {
			name := o.Get("tag").String()
			if r := c.Get("remarks").String(); r != "" {
				if len(proxies) == 1 {
					name = r
				} else {
					name = r + " / " + name
				}
			}
			nodes = append(nodes, nodeFromOutbound(o, name))
		}
	}
	return
}

func nodeFromOutbound(o gjson.Result, name string) Node {
	out := NormalizeOutbound([]byte(o.Raw))
	if name == "" {
		name = o.Get("protocol").String()
	}
	return Node{Name: name, Outbound: CleanNode(out)}
}

// CleanNode drops the parts of an outbound that only make sense inside the
// config it came from: its tag and references to other outbounds.
func CleanNode(out []byte) []byte {
	return Del(Del(out, "tag"), "streamSettings.sockopt.dialerProxy")
}

// IsProxy reports whether an outbound protocol forwards to a remote server.
func IsProxy(protocol string) bool {
	switch protocol {
	case "vless", "vmess", "trojan", "shadowsocks", "socks", "http", "hysteria", "wireguard", "masque":
		return true
	}
	return false
}

func decodeB64(s string) ([]byte, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	return base64.RawStdEncoding.DecodeString(s)
}

// ParseLink parses one share link into a node.
func ParseLink(link string) (Node, error) {
	scheme, rest, ok := strings.Cut(link, "://")
	if !ok {
		return Node{}, ErrUnsupportedLink
	}
	var n Node
	var err error
	switch strings.ToLower(scheme) {
	case "vmess":
		n, err = parseVMess(link, rest)
	case "ss":
		n, err = parseSS(rest)
	case "vless", "trojan", "hysteria2", "hy2", "socks", "socks5":
		n, err = parseURL(link)
	default:
		return Node{}, fmt.Errorf("%w: %s", ErrUnsupportedLink, scheme)
	}
	if err != nil {
		return Node{}, err
	}
	if n.Name == "" {
		n.Name = net.JoinHostPort(Get(n.Outbound, "settings.address").String(), Get(n.Outbound, "settings.port").String())
	}
	return n, nil
}

func hostPort(u *url.URL, def int) (string, int, error) {
	if u.Hostname() == "" {
		return "", 0, errors.New("missing server address")
	}
	if u.Port() == "" {
		if def > 0 {
			return u.Hostname(), def, nil
		}
		return "", 0, errors.New("missing port")
	}
	p, err := parsePort(u.Port())
	return u.Hostname(), p, err
}

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid port %q", s)
	}
	return p, nil
}

func parseURL(link string) (Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return Node{}, errors.New("malformed URL")
	}
	q := u.Query()
	scheme := strings.ToLower(u.Scheme)
	def := 0
	if scheme == "hysteria2" || scheme == "hy2" {
		def = 443
	}
	host, port, err := hostPort(u, def)
	if err != nil {
		return Node{}, err
	}
	user := u.User.Username()
	base := Obj{}.Set("address", host).Set("port", port)
	out := Obj{}

	switch scheme {
	case "vless":
		if user == "" {
			return Node{}, errors.New("missing UUID")
		}
		enc := q.Get("encryption")
		if enc == "" {
			enc = "none"
		}
		out = out.Set("protocol", "vless").
			Set("settings", base.Set("id", user).Set("encryption", enc).Opt("flow", q.Get("flow")))
		stream, err := streamFromQuery(q, "none")
		if err != nil {
			return Node{}, err
		}
		out = out.Set("streamSettings", stream)
	case "trojan":
		if user == "" {
			return Node{}, errors.New("missing password")
		}
		stream, err := streamFromQuery(q, "tls")
		if err != nil {
			return Node{}, err
		}
		out = out.Set("protocol", "trojan").Set("settings", base.Set("password", user)).Set("streamSettings", stream)
	case "hysteria2", "hy2":
		auth := user
		if p, ok := u.User.Password(); ok {
			auth += ":" + p
		}
		tls := Obj{}.Opt("serverName", q.Get("sni")).Set("alpn", []string{"h3"}).
			Opt("pinnedPeerCertSha256", strings.ReplaceAll(q.Get("pinSHA256"), ":", ""))
		stream := Obj{}.Set("network", "hysteria").Set("security", "tls").Set("tlsSettings", tls).
			Set("hysteriaSettings", Obj{}.Set("version", 2).Set("auth", auth))
		if q.Get("obfs") == "salamander" {
			stream = stream.Set("finalmask", Obj{}.Set("udp", []Obj{
				Obj{}.Set("type", "salamander").Set("settings", Obj{}.Set("password", q.Get("obfs-password"))),
			}))
		}
		out = out.Set("protocol", "hysteria").
			Set("settings", Obj{}.Set("version", 2).Set("address", host).Set("port", port)).
			Set("streamSettings", stream)
	default: // socks
		pass, hasPass := u.User.Password()
		if user != "" && !hasPass { // base64(user:pass)
			if dec, err := decodeB64(user); err == nil {
				if a, b, ok := strings.Cut(string(dec), ":"); ok {
					user, pass = a, b
				}
			}
		}
		out = out.Set("protocol", "socks").Set("settings", base.Opt("user", user).Opt("pass", pass))
	}
	return Node{Name: u.Fragment, Outbound: JSON(out)}, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// CanonNetwork maps transport aliases to the names used in configs we write.
func CanonNetwork(n string) string {
	switch strings.ToLower(n) {
	case "", "tcp", "raw":
		return "raw"
	case "xhttp", "splithttp":
		return "xhttp"
	case "ws", "websocket":
		return "ws"
	case "kcp", "mkcp":
		return "mkcp"
	}
	return strings.ToLower(n)
}

func streamFromQuery(q url.Values, defSecurity string) (Obj, error) {
	network := CanonNetwork(q.Get("type"))
	s := Obj{}.Set("network", network)
	security := q.Get("security")
	if security == "" {
		security = defSecurity
	}
	s = s.Set("security", security)
	switch security {
	case "none":
	case "tls":
		fp := q.Get("fp")
		s = s.Set("tlsSettings", Obj{}.Opt("serverName", q.Get("sni")).Opt("fingerprint", fp).
			Opt("alpn", splitList(q.Get("alpn"))).Opt("echConfigList", q.Get("ech")).
			Opt("pinnedPeerCertSha256", q.Get("pcs")).Opt("verifyPeerCertByName", q.Get("vcn")))
	case "reality":
		if q.Get("pbk") == "" {
			return nil, errors.New("REALITY link without public key (pbk)")
		}
		fp := q.Get("fp")
		if fp == "" {
			fp = "chrome"
		}
		s = s.Set("realitySettings", Obj{}.Opt("serverName", q.Get("sni")).Set("fingerprint", fp).
			Set("publicKey", q.Get("pbk")).Opt("shortId", q.Get("sid")).
			Opt("mldsa65Verify", q.Get("pqv")).Opt("spiderX", q.Get("spx")))
	default:
		return nil, fmt.Errorf("unsupported security %q", security)
	}
	host, path := q.Get("host"), q.Get("path")
	switch network {
	case "raw":
		if q.Get("headerType") == "http" {
			req := Obj{}.Opt("path", splitList(path))
			if h := splitList(host); len(h) > 0 {
				req = req.Set("headers", Obj{}.Set("Host", h))
			}
			s = s.Set("rawSettings", Obj{}.Set("header", Obj{}.Set("type", "http").Set("request", req)))
		}
	case "ws", "httpupgrade":
		s = s.Set(network+"Settings", Obj{}.Opt("host", host).Set("path", orStr(path, "/")))
	case "xhttp":
		x := Obj{}.Opt("host", host).Set("path", orStr(path, "/")).Opt("mode", q.Get("mode"))
		if e := q.Get("extra"); e != "" {
			if !gjson.Valid(e) || !gjson.Parse(e).IsObject() {
				return nil, errors.New("invalid xhttp extra")
			}
			x = x.Set("extra", json.RawMessage(e))
		}
		s = s.Set("xhttpSettings", x)
	case "grpc":
		s = s.Set("grpcSettings", Obj{}.Set("serviceName", q.Get("serviceName")).
			Opt("authority", q.Get("authority")).Opt("multiMode", q.Get("mode") == "multi"))
	case "mkcp":
	default:
		return nil, fmt.Errorf("unsupported transport %q", network)
	}
	if fm := q.Get("fm"); fm != "" {
		if !gjson.Valid(fm) || !gjson.Parse(fm).IsObject() {
			return nil, errors.New("invalid finalmask")
		}
		s = s.Set("finalmask", json.RawMessage(fm))
	}
	return s, nil
}

func orStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func parseVMess(link, rest string) (Node, error) {
	body, frag, _ := strings.Cut(rest, "#")
	dec, err := decodeB64(body)
	if err != nil || !gjson.ValidBytes(dec) {
		if strings.Contains(body, "@") { // vmess://uuid@host:port?... as used by some clients
			return parseVMessURL(link)
		}
		return Node{}, errors.New("malformed vmess link")
	}
	v := gjson.ParseBytes(dec)
	port, err := parsePort(v.Get("port").String())
	if err != nil {
		return Node{}, err
	}
	if v.Get("add").String() == "" || v.Get("id").String() == "" {
		return Node{}, errors.New("vmess link without address or id")
	}
	if a := v.Get("aid").String(); a != "" && a != "0" {
		return Node{}, errors.New("vmess alterId is no longer supported by xray")
	}
	q := url.Values{}
	set := func(k, field string) { q.Set(k, v.Get(field).String()) }
	set("type", "net")
	set("security", "tls")
	set("sni", "sni")
	set("fp", "fp")
	set("alpn", "alpn")
	set("host", "host")
	set("path", "path")
	switch CanonNetwork(q.Get("type")) {
	case "raw":
		q.Set("headerType", v.Get("type").String())
	case "grpc":
		q.Set("serviceName", v.Get("path").String())
		q.Set("mode", v.Get("type").String())
	case "xhttp":
		q.Set("mode", v.Get("type").String())
	}
	stream, err := streamFromQuery(q, "none")
	if err != nil {
		return Node{}, err
	}
	out := Obj{}.Set("protocol", "vmess").
		Set("settings", Obj{}.Set("address", v.Get("add").String()).Set("port", port).
			Set("id", v.Get("id").String()).Set("security", orStr(v.Get("scy").String(), "auto"))).
		Set("streamSettings", stream)
	name := v.Get("ps").String()
	if name == "" {
		name, _ = url.PathUnescape(frag)
	}
	return Node{Name: name, Outbound: JSON(out)}, nil
}

func parseVMessURL(link string) (Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return Node{}, errors.New("malformed vmess link")
	}
	host, port, err := hostPort(u, 0)
	if err != nil {
		return Node{}, err
	}
	stream, err := streamFromQuery(u.Query(), "none")
	if err != nil {
		return Node{}, err
	}
	out := Obj{}.Set("protocol", "vmess").
		Set("settings", Obj{}.Set("address", host).Set("port", port).Set("id", u.User.Username()).
			Set("security", orStr(u.Query().Get("encryption"), "auto"))).
		Set("streamSettings", stream)
	return Node{Name: u.Fragment, Outbound: JSON(out)}, nil
}

func parseSS(rest string) (Node, error) {
	body, frag, _ := strings.Cut(rest, "#")
	name, _ := url.PathUnescape(frag)
	body, query, _ := strings.Cut(body, "?")
	if q, _ := url.ParseQuery(query); q.Get("plugin") != "" {
		return Node{}, errors.New("shadowsocks plugins are not supported by xray")
	}
	body = strings.TrimSuffix(body, "/")
	i := strings.LastIndexByte(body, '@')
	if i < 0 { // legacy: everything is base64
		dec, err := decodeB64(body)
		if err != nil {
			return Node{}, errors.New("malformed shadowsocks link")
		}
		body = string(dec)
		if i = strings.LastIndexByte(body, '@'); i < 0 {
			return Node{}, errors.New("malformed shadowsocks link")
		}
		body = url.PathEscape(body[:i]) + body[i:]
		i = strings.LastIndexByte(body, '@')
	}
	info, err := url.PathUnescape(body[:i])
	if err != nil {
		return Node{}, errors.New("malformed shadowsocks link")
	}
	if !strings.Contains(info, ":") {
		dec, err := decodeB64(info)
		if err != nil {
			return Node{}, errors.New("malformed shadowsocks link")
		}
		info = string(dec)
	}
	method, pass, ok := strings.Cut(info, ":")
	if !ok || pass == "" {
		return Node{}, errors.New("shadowsocks link without password")
	}
	host, ps, err := net.SplitHostPort(body[i+1:])
	if err != nil {
		return Node{}, errors.New("malformed shadowsocks address")
	}
	port, err := parsePort(ps)
	if err != nil {
		return Node{}, err
	}
	out := Obj{}.Set("protocol", "shadowsocks").
		Set("settings", Obj{}.Set("address", host).Set("port", port).Set("method", method).Set("password", pass))
	return Node{Name: name, Outbound: JSON(out)}, nil
}

// BuildLink renders a client outbound as a share link.
func BuildLink(name string, out []byte) (string, error) {
	out = NormalizeOutbound(out)
	s := Get(out, "settings")
	addr, port := s.Get("address").String(), s.Get("port").String()
	if addr == "" || port == "" {
		return "", errors.New("outbound has no server address")
	}
	hp := net.JoinHostPort(strings.Trim(addr, "[]"), port)
	frag := "#" + url.PathEscape(name)
	switch proto := Get(out, "protocol").String(); proto {
	case "vless":
		q := streamQuery(out)
		q = append([][2]string{{"encryption", orStr(s.Get("encryption").String(), "none")}, {"flow", s.Get("flow").String()}}, q...)
		return "vless://" + url.PathEscape(s.Get("id").String()) + "@" + hp + encodeQuery(q) + frag, nil
	case "trojan":
		return "trojan://" + url.QueryEscape(s.Get("password").String()) + "@" + hp + encodeQuery(streamQuery(out)) + frag, nil
	case "vmess":
		return vmessLink(name, addr, port, s, out), nil
	case "shadowsocks":
		m, p := s.Get("method").String(), s.Get("password").String()
		info := base64.RawURLEncoding.EncodeToString([]byte(m + ":" + p))
		if strings.HasPrefix(m, "2022-") { // SIP022 requires plain percent-encoding
			info = url.QueryEscape(m) + ":" + url.QueryEscape(p)
		}
		return "ss://" + info + "@" + hp + frag, nil
	case "socks":
		info := ""
		if u := s.Get("user").String(); u != "" {
			info = base64.RawURLEncoding.EncodeToString([]byte(u+":"+s.Get("pass").String())) + "@"
		}
		return "socks://" + info + hp + frag, nil
	case "hysteria":
		st := Get(out, "streamSettings")
		q := [][2]string{{"sni", st.Get("tlsSettings.serverName").String()}, {"pinSHA256", st.Get("tlsSettings.pinnedPeerCertSha256").String()}}
		for _, m := range st.Get("finalmask.udp").Array() {
			if m.Get("type").String() == "salamander" {
				q = append(q, [2]string{"obfs", "salamander"}, [2]string{"obfs-password", m.Get("settings.password").String()})
			}
		}
		return "hysteria2://" + url.QueryEscape(st.Get("hysteriaSettings.auth").String()) + "@" + hp + encodeQuery(q) + frag, nil
	default:
		return "", fmt.Errorf("%s has no share link format", proto)
	}
}

func encodeQuery(q [][2]string) string {
	var parts []string
	for _, e := range q {
		if e[1] != "" {
			parts = append(parts, e[0]+"="+strings.ReplaceAll(url.QueryEscape(e[1]), "+", "%20"))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "?" + strings.Join(parts, "&")
}

// Network returns the canonical transport of an inbound or outbound.
func Network(doc []byte) string {
	return CanonNetwork(first(Get(doc, "streamSettings.method"), Get(doc, "streamSettings.network")).String())
}

func streamQuery(out []byte) [][2]string {
	st := Get(out, "streamSettings")
	network := Network(out)
	wire := network
	switch network { // names used by the share link convention
	case "raw":
		wire = "tcp"
	case "mkcp":
		wire = "kcp"
	}
	q := [][2]string{{"type", wire}}
	add := func(k, v string) { q = append(q, [2]string{k, v}) }
	security := orStr(st.Get("security").String(), "none")
	add("security", security)
	switch security {
	case "tls":
		t := st.Get("tlsSettings")
		add("sni", t.Get("serverName").String())
		add("fp", t.Get("fingerprint").String())
		add("alpn", strings.Join(Strings(t.Get("alpn")), ","))
		add("ech", t.Get("echConfigList").String())
		add("pcs", t.Get("pinnedPeerCertSha256").String())
		add("vcn", t.Get("verifyPeerCertByName").String())
	case "reality":
		t := st.Get("realitySettings")
		add("sni", t.Get("serverName").String())
		add("fp", orStr(t.Get("fingerprint").String(), "chrome"))
		add("pbk", first(t.Get("password"), t.Get("publicKey")).String())
		add("sid", t.Get("shortId").String())
		add("pqv", t.Get("mldsa65Verify").String())
		add("spx", t.Get("spiderX").String())
	}
	switch network {
	case "raw":
		h := first(st.Get("rawSettings"), st.Get("tcpSettings")).Get("header")
		if h.Get("type").String() == "http" {
			add("headerType", "http")
			add("host", strings.Join(Strings(h.Get("request.headers.Host")), ","))
			add("path", strings.Join(Strings(h.Get("request.path")), ","))
		}
	case "ws", "httpupgrade":
		t := st.Get(network + "Settings")
		add("host", first(t.Get("host"), t.Get("headers.Host")).String())
		add("path", t.Get("path").String())
	case "xhttp":
		t := first(st.Get("xhttpSettings"), st.Get("splithttpSettings"))
		add("host", t.Get("host").String())
		add("path", t.Get("path").String())
		add("mode", t.Get("mode").String())
		if e := t.Get("extra"); e.IsObject() {
			add("extra", string(Compact([]byte(e.Raw))))
		}
	case "grpc":
		t := st.Get("grpcSettings")
		add("serviceName", t.Get("serviceName").String())
		add("authority", t.Get("authority").String())
		if t.Get("multiMode").Bool() {
			add("mode", "multi")
		} else {
			add("mode", "gun")
		}
	}
	if fm := st.Get("finalmask"); fm.IsObject() {
		add("fm", string(Compact([]byte(fm.Raw))))
	}
	return q
}

// Compact removes insignificant whitespace.
func Compact(b []byte) []byte {
	v := json.RawMessage(b)
	return JSON(v)
}

func vmessLink(name, addr, port string, s gjson.Result, out []byte) string {
	q := map[string]string{}
	query := streamQuery(out)
	for _, e := range query {
		q[e[0]] = e[1]
	}
	for _, k := range []string{"pbk", "extra", "ech", "pcs", "vcn", "fm", "authority"} {
		if q[k] != "" { // the usual base64 form has no place for these
			query = append([][2]string{{"encryption", orStr(s.Get("security").String(), "auto")}}, query...)
			return "vmess://" + url.PathEscape(s.Get("id").String()) + "@" + net.JoinHostPort(strings.Trim(addr, "[]"), port) +
				encodeQuery(query) + "#" + url.PathEscape(name)
		}
	}
	typ, path := orStr(q["headerType"], "none"), q["path"]
	if q["type"] == "grpc" {
		typ, path = q["mode"], q["serviceName"]
	} else if q["type"] == "xhttp" {
		typ = orStr(q["mode"], "auto")
	}
	tls := q["security"]
	if tls == "none" {
		tls = ""
	}
	v := Obj{}.Set("v", "2").Set("ps", name).Set("add", addr).Set("port", port).
		Set("id", s.Get("id").String()).Set("aid", "0").Set("scy", orStr(s.Get("security").String(), "auto")).
		Set("net", q["type"]).Set("type", typ).Set("host", q["host"]).Set("path", path).
		Set("tls", tls).Set("sni", q["sni"]).Set("alpn", q["alpn"]).Set("fp", q["fp"])
	return "vmess://" + base64.StdEncoding.EncodeToString(JSON(v))
}
