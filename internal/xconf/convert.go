package xconf

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/tidwall/gjson"
)

// InboundOptions supplies what a client side node does not know about the
// server it connects to.
type InboundOptions struct {
	Tag        string
	Listen     string
	Port       int
	PrivateKey string // REALITY; generated when empty
	Target     string // REALITY; defaults to <sni>:443
	CertFile   string // TLS
	KeyFile    string // TLS
}

// OutboundToInbound builds the server side counterpart of a client outbound.
// notes lists values that had to be invented, because they mean the original
// node will not connect to this inbound unchanged.
func OutboundToInbound(out []byte, o InboundOptions) (in []byte, notes []string, err error) {
	out = NormalizeOutbound(out)
	s := Get(out, "settings")
	st := Get(out, "streamSettings")
	proto := Get(out, "protocol").String()
	if o.Port == 0 {
		o.Port = int(s.Get("port").Int())
	}
	if o.Listen == "" {
		o.Listen = "0.0.0.0"
	}

	settings := Obj{}
	switch proto {
	case "vless":
		dec := "none"
		if e := s.Get("encryption").String(); e != "" && e != "none" {
			dec = NewVLESSDecryption()
			notes = append(notes, "VLESS encryption keys were regenerated")
		}
		flow := strings.TrimSuffix(s.Get("flow").String(), "-udp443")
		settings = settings.Set("clients", []Obj{Obj{}.Set("id", s.Get("id").String()).Opt("flow", flow)}).Set("decryption", dec)
	case "vmess":
		settings = settings.Set("clients", []Obj{Obj{}.Set("id", s.Get("id").String())})
	case "trojan":
		settings = settings.Set("clients", []Obj{Obj{}.Set("password", s.Get("password").String())})
	case "shadowsocks":
		method, pass := s.Get("method").String(), s.Get("password").String()
		settings = settings.Set("method", method)
		server, user, multi := strings.Cut(pass, ":")
		if strings.HasPrefix(method, "2022-") && multi {
			settings = settings.Set("password", server).Set("clients", []Obj{Obj{}.Set("password", user)})
		} else {
			settings = settings.Set("password", pass)
		}
		settings = settings.Set("network", "tcp,udp")
	case "socks", "http":
		if u := s.Get("user").String(); u != "" {
			if proto == "socks" {
				settings = settings.Set("auth", "password")
			}
			settings = settings.Set("accounts", []Obj{Obj{}.Set("user", u).Set("pass", s.Get("pass").String())})
		}
		if proto == "socks" {
			settings = settings.Set("udp", true)
		}
	case "hysteria":
		settings = settings.Set("version", 2).Set("clients", []Obj{Obj{}.Set("auth", st.Get("hysteriaSettings.auth").String())})
	default:
		return nil, nil, fmt.Errorf("%s cannot be used as an inbound", proto)
	}

	res := Obj{}.Set("tag", o.Tag).Set("listen", o.Listen).Set("port", o.Port).Set("protocol", proto).Set("settings", settings)
	if st.Exists() {
		stream, n, err := serverStream(out, st, o)
		if err != nil {
			return nil, nil, err
		}
		notes = append(notes, n...)
		res = res.Set("streamSettings", stream)
	}
	if proto != "socks" && proto != "http" {
		res = res.Set("sniffing", DefaultSniffing())
	}
	return JSON(res), notes, nil
}

// DefaultSniffing is the sniffing block used for new inbounds.
func DefaultSniffing() Obj {
	return Obj{}.Set("enabled", true).Set("destOverride", []string{"http", "tls", "quic"})
}

func serverStream(out []byte, st gjson.Result, o InboundOptions) (Obj, []string, error) {
	var notes []string
	network := Network(out)
	security := orStr(st.Get("security").String(), "none")
	s := Obj{}.Set("network", network).Set("security", security)
	switch security {
	case "tls":
		if o.CertFile == "" || o.KeyFile == "" {
			return nil, nil, errors.New("a TLS inbound needs a certificate file and a key file")
		}
		t := st.Get("tlsSettings")
		s = s.Set("tlsSettings", Obj{}.Opt("serverName", t.Get("serverName").String()).Opt("alpn", Strings(t.Get("alpn"))).
			Set("certificates", []Obj{Obj{}.Set("certificateFile", o.CertFile).Set("keyFile", o.KeyFile)}))
	case "reality":
		t := st.Get("realitySettings")
		sni := t.Get("serverName").String()
		if sni == "" {
			return nil, nil, errors.New("the node has no REALITY serverName")
		}
		if o.PrivateKey == "" {
			o.PrivateKey, _ = NewX25519()
			notes = append(notes, "a new REALITY key pair was generated")
		} else if pub, err := X25519Public(o.PrivateKey); err != nil {
			return nil, nil, errors.New("invalid REALITY private key")
		} else if pub != first(t.Get("password"), t.Get("publicKey")).String() {
			notes = append(notes, "the private key does not belong to the node's public key")
		}
		s = s.Set("realitySettings", Obj{}.Set("target", orStr(o.Target, net.JoinHostPort(sni, "443"))).
			Set("serverNames", []string{sni}).Set("privateKey", o.PrivateKey).
			Set("shortIds", []string{t.Get("shortId").String()}))
	}
	key := network + "Settings"
	src := st.Get(key)
	if !src.Exists() {
		src = st.Get(map[string]string{"raw": "tcpSettings", "xhttp": "splithttpSettings", "mkcp": "kcpSettings"}[network])
	}
	if network == "mkcp" {
		key = "kcpSettings"
	}
	if network == "hysteria" {
		s = s.Set(key, Obj{}.Set("version", 2))
	} else if src.IsObject() {
		raw := []byte(src.Raw)
		// Client-only knobs that would be meaningless or rejected on a server.
		for _, p := range []string{"extra.xmux", "extra.downloadSettings", "xmux", "downloadSettings", "headers.Host"} {
			raw = Del(raw, p)
		}
		s = s.Set(key, json.RawMessage(raw))
	}
	if fm := st.Get("finalmask"); fm.IsObject() {
		s = s.Set("finalmask", json.RawMessage(fm.Raw))
	}
	return s, notes, nil
}

// Share is one shareable client of an inbound.
type Share struct {
	User     string // email or index, empty when the inbound has a single anonymous user
	Outbound []byte
}

// InboundShares derives the client outbounds for every user of an inbound.
// addr is the public server address; sni is used for TLS when the inbound does
// not name one itself.
func InboundShares(in []byte, addr, sni string) ([]Share, error) {
	in = NormalizeInbound(in)
	proto := Get(in, "protocol").String()
	s := Get(in, "settings")
	port := FirstPort(Get(in, "port"))
	if port == 0 {
		return nil, errors.New("the inbound has no usable port")
	}
	base := Obj{}.Set("address", addr).Set("port", port)
	users := first(s.Get("clients"), s.Get("users"), s.Get("accounts")).Array()

	type client struct {
		user     string
		settings Obj
		auth     string
	}
	var clients []client
	each := func(f func(u gjson.Result) Obj) {
		for i, u := range users {
			name := first(u.Get("email"), u.Get("user")).String()
			if name == "" && len(users) > 1 {
				name = fmt.Sprintf("#%d", i+1)
			}
			clients = append(clients, client{user: name, settings: f(u)})
		}
	}
	switch proto {
	case "vless":
		enc, err := VLESSEncryption(s.Get("decryption").String())
		if err != nil {
			return nil, err
		}
		each(func(u gjson.Result) Obj {
			return base.Set("id", u.Get("id").String()).Set("encryption", enc).
				Opt("flow", first(u.Get("flow"), s.Get("flow")).String())
		})
	case "vmess":
		each(func(u gjson.Result) Obj { return base.Set("id", u.Get("id").String()).Set("security", "auto") })
	case "trojan":
		each(func(u gjson.Result) Obj { return base.Set("password", u.Get("password").String()) })
	case "shadowsocks":
		method, pass := s.Get("method").String(), s.Get("password").String()
		if len(users) == 0 {
			clients = []client{{settings: base.Set("method", method).Set("password", pass)}}
			break
		}
		each(func(u gjson.Result) Obj {
			if strings.HasPrefix(method, "2022-") {
				return base.Set("method", method).Set("password", pass+":"+u.Get("password").String())
			}
			return base.Set("method", orStr(u.Get("method").String(), method)).Set("password", u.Get("password").String())
		})
	case "socks":
		if len(users) == 0 {
			clients = []client{{settings: base}}
			break
		}
		each(func(u gjson.Result) Obj {
			return base.Set("user", u.Get("user").String()).Set("pass", u.Get("pass").String())
		})
	case "hysteria":
		each(func(u gjson.Result) Obj { return Obj{}.Set("version", 2).Set("address", addr).Set("port", port) })
		for i, u := range users {
			clients[i].auth = u.Get("auth").String()
		}
		if a := Get(in, "streamSettings.hysteriaSettings.auth").String(); len(users) == 0 && a != "" {
			clients = []client{{settings: Obj{}.Set("version", 2).Set("address", addr).Set("port", port), auth: a}}
		}
	default:
		return nil, fmt.Errorf("%s inbounds have no share link", proto)
	}
	if len(clients) == 0 {
		return nil, errors.New("the inbound has no users")
	}
	var shares []Share
	for _, c := range clients {
		out := Obj{}.Set("protocol", proto).Set("settings", c.settings)
		if st := Get(in, "streamSettings"); st.Exists() {
			stream, err := clientStream(in, st, sni, c.auth)
			if err != nil {
				return nil, err
			}
			out = out.Set("streamSettings", stream)
		}
		shares = append(shares, Share{User: c.user, Outbound: JSON(out)})
	}
	return shares, nil
}

func clientStream(in []byte, st gjson.Result, sni, hyAuth string) (Obj, error) {
	network := Network(in)
	security := orStr(st.Get("security").String(), "none")
	s := Obj{}.Set("network", network).Set("security", security)
	switch security {
	case "tls":
		t := st.Get("tlsSettings")
		s = s.Set("tlsSettings", Obj{}.Opt("serverName", orStr(t.Get("serverName").String(), sni)).
			Opt("alpn", Strings(t.Get("alpn"))).Set("fingerprint", "chrome"))
	case "reality":
		t := st.Get("realitySettings")
		pub, err := X25519Public(t.Get("privateKey").String())
		if err != nil {
			return nil, errors.New("invalid REALITY private key")
		}
		verify := ""
		if seed := t.Get("mldsa65Seed").String(); seed != "" {
			if verify, err = MLDSA65Verify(seed); err != nil {
				return nil, errors.New("invalid mldsa65Seed")
			}
		}
		s = s.Set("realitySettings", Obj{}.Set("serverName", t.Get("serverNames.0").String()).Set("fingerprint", "chrome").
			Set("publicKey", pub).Opt("shortId", t.Get("shortIds.0").String()).Opt("mldsa65Verify", verify))
	}
	key := network + "Settings"
	if network == "hysteria" {
		s = s.Set(key, Obj{}.Set("version", 2).Set("auth", hyAuth))
	} else {
		src := st.Get(key)
		if !src.Exists() {
			src = st.Get(map[string]string{"raw": "tcpSettings", "xhttp": "splithttpSettings"}[network])
		}
		if src.IsObject() {
			s = s.Set(key, json.RawMessage(src.Raw))
		}
	}
	if fm := st.Get("finalmask"); fm.IsObject() {
		s = s.Set("finalmask", json.RawMessage(fm.Raw))
	}
	return s, nil
}

// NewProfile returns a starter config. kind is "client", "server" or "empty".
func NewProfile(kind string) []byte {
	direct := Obj{}.Set("tag", "direct").Set("protocol", "freedom")
	block := Obj{}.Set("tag", "block").Set("protocol", "blackhole")
	c := Obj{}.Set("log", Obj{}.Set("loglevel", "warning"))
	inbounds := []Obj{}
	if kind == "client" {
		inbounds = append(inbounds, Obj{}.Set("tag", "socks").Set("listen", "127.0.0.1").Set("port", 10808).
			Set("protocol", "socks").Set("settings", Obj{}.Set("udp", true)).Set("sniffing", DefaultSniffing()))
	}
	return Pretty(JSON(c.Set("inbounds", inbounds).Set("outbounds", []Obj{direct, block}).
		Set("routing", Obj{}.Set("domainStrategy", "AsIs").Set("rules", []Obj{}))))
}

// AddOutbound inserts an outbound under a unique tag. The first proxy added to
// a config becomes the default route (first position); later ones are appended.
func AddOutbound(cfg, out []byte, tag string) (newCfg []byte, usedTag string, becameDefault bool) {
	items := Items(cfg, "outbounds")
	usedTag = UniqueTag(orStr(tag, Get(out, "protocol").String()), Tags(cfg, "outbounds"))
	out = withTag(out, usedTag)
	if len(items) == 0 || !IsProxy(Get(items[0], "protocol").String()) {
		return SetItems(cfg, "outbounds", append([][]byte{out}, items...)), usedTag, true
	}
	return SetItems(cfg, "outbounds", append(items, out)), usedTag, false
}

// AddInbound appends an inbound under a unique tag.
func AddInbound(cfg, in []byte, tag string) ([]byte, string) {
	t := UniqueTag(orStr(tag, Get(in, "protocol").String()), Tags(cfg, "inbounds"))
	return SetItems(cfg, "inbounds", append(Items(cfg, "inbounds"), withTag(in, t))), t
}

// withTag sets the tag, putting it first so configs stay readable.
func withTag(doc []byte, tag string) []byte {
	o := Obj{}.Set("tag", tag)
	gjson.ParseBytes(doc).ForEach(func(k, v gjson.Result) bool {
		if k.String() != "tag" {
			o = o.Set(k.String(), json.RawMessage(v.Raw))
		}
		return true
	})
	return JSON(o)
}

// RenameTag renames an inbound or outbound and updates references to it.
func RenameTag(cfg []byte, side, from, to string) []byte {
	if from == to || from == "" {
		return cfg
	}
	rules := Items(cfg, "routing.rules")
	for i, r := range rules {
		if side == "outbounds" && Get(r, "outboundTag").String() == from {
			rules[i] = Set(r, "outboundTag", to)
		}
		if side == "inbounds" {
			if tags := Strings(Get(r, "inboundTag")); len(tags) > 0 {
				hit := false
				for j, t := range tags {
					if t == from {
						tags[j], hit = to, true
					}
				}
				if hit {
					rules[i] = Set(r, "inboundTag", tags)
				}
			}
		}
	}
	if len(rules) > 0 {
		cfg = SetItems(cfg, "routing.rules", rules)
	}
	if side == "outbounds" {
		outs := Items(cfg, "outbounds")
		for i, o := range outs {
			if Get(o, "streamSettings.sockopt.dialerProxy").String() == from {
				outs[i] = Set(o, "streamSettings.sockopt.dialerProxy", to)
			}
		}
		if len(outs) > 0 {
			cfg = SetItems(cfg, "outbounds", outs)
		}
	}
	return cfg
}
