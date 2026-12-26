package xconf

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Vectors produced by "xray x25519", "xray vlessenc" and "xray mldsa65" (26.12.22).
func TestKeyDerivationMatchesXray(t *testing.T) {
	if p, err := X25519Public("wM24b3v33A9dbZAlB6mXcssLdlODBzDKgyCmdHVURUk"); err != nil || p != "ibszpKfgYTGOfFpxMYSY9MID1qPZGpsJ9f4WAbBgzVc" {
		t.Errorf("x25519: %s %v", p, err)
	}
	e, err := VLESSEncryption("mlkem768x25519plus.native.600s.KCwd4BeDrS--PkK9_73RoGFQmFJactSuDyRdXpo3BWw")
	if err != nil || e != "mlkem768x25519plus.native.0rtt.hWlDH0d6PPpFnQ19YQL2raJxzLoEq1BKYBNFGb6dQ38" {
		t.Errorf("vless x25519: %s %v", e, err)
	}
	e, err = VLESSEncryption("mlkem768x25519plus.native.600s.PnwxCBorYKT6OnAM2SYwQ9GbQXgdyhdSN_tFLQKj3fR0jgjCncyegT7kg0IxeaEs6MN7gfRBNH1I0DIDjjVekg")
	if err != nil || sha(e) != "279fa5cc0d7d175b51582986309562c531c7b5026d1ea00b67ebfec2d8350aba" {
		t.Errorf("vless mlkem: %s %v", e, err)
	}
	v, err := MLDSA65Verify("QrwBbKhL_YvXPOpNnv_797wOw6EUaJQ1anQwBHFNEpg")
	if err != nil || sha(v) != "33fac864f33d9480a7a478712e994eb30d232421d22da4090f621092896aea15" {
		t.Errorf("mldsa65: %s %v", clip(v, 40), err)
	}
}

const uid = "5783a3e7-e373-51cd-8642-c83782b807c5"

var links = map[string]string{
	"reality": "vless://" + uid + "@example.com:443?encryption=none&flow=xtls-rprx-vision&type=tcp&security=reality&sni=www.example.org&fp=firefox&pbk=ibszpKfgYTGOfFpxMYSY9MID1qPZGpsJ9f4WAbBgzVc&sid=0123abcd&spx=%2Fx#HK%20%E9%A6%99%E6%B8%AF",
	"xhttp":   "vless://" + uid + "@[2001:db8::1]:8443?encryption=none&type=xhttp&security=tls&sni=a.example.com&fp=chrome&alpn=h2%2Chttp%2F1.1&host=a.example.com&path=%2Fp&mode=auto&extra=%7B%22xPaddingBytes%22%3A%22100-1000%22%7D#x",
	"ws":      "vless://" + uid + "@1.2.3.4:443?encryption=none&type=ws&security=tls&sni=a.example.com&host=a.example.com&path=%2Fws%3Fed%3D2048#ws",
	"grpc":    "trojan://p%40ss%3Aword@1.2.3.4:443?type=grpc&security=tls&sni=a.example.com&serviceName=svc&mode=gun#g",
	"ss":      "ss://" + base64.RawURLEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@1.2.3.4:8388#ss",
	"ss2022":  "ss://2022-blake3-aes-128-gcm:" + "MTIzNDU2Nzg5MDEyMzQ1Ng%3D%3D" + "@1.2.3.4:8388#ss22",
	"socks":   "socks://" + base64.RawURLEncoding.EncodeToString([]byte("u:p")) + "@1.2.3.4:1080#s",
	"hy2":     "hysteria2://auth@1.2.3.4:443?sni=a.example.com&obfs=salamander&obfs-password=pw#hy",
}

func TestLinkRoundTrip(t *testing.T) {
	for name, l := range links {
		n, err := ParseLink(l)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := BuildLink(n.Name, n.Outbound)
		if err != nil || got != l {
			t.Errorf("%s:\n in  %s\n out %s (%v)", name, l, got, err)
		}
	}
}

func TestVMessRoundTrip(t *testing.T) {
	v := `{"v":"2","ps":"节点","add":"1.2.3.4","port":443,"id":"` + uid + `","aid":0,"net":"ws","type":"none","host":"h.example.com","path":"/v","tls":"tls","sni":"h.example.com"}`
	n, err := ParseLink("vmess://" + base64.StdEncoding.EncodeToString([]byte(v)))
	if err != nil {
		t.Fatal(err)
	}
	if n.Name != "节点" || Get(n.Outbound, "settings.port").Int() != 443 || Get(n.Outbound, "streamSettings.wsSettings.path").String() != "/v" {
		t.Errorf("%s %s", n.Name, n.Outbound)
	}
	l, _ := BuildLink(n.Name, n.Outbound)
	n2, err := ParseLink(l)
	if err != nil || !Equal(n.Outbound, n2.Outbound) {
		t.Errorf("not stable: %s", n2.Outbound)
	}
}

func TestParseLinksForms(t *testing.T) {
	body := links["reality"] + "\r\n" + links["ss"] + "\nfoo://bar\n"
	for _, in := range []string{body, base64.StdEncoding.EncodeToString([]byte(body))} {
		nodes, errs := ParseLinks(in)
		if len(nodes) != 2 || len(errs) != 1 {
			t.Errorf("%d nodes, errs %v", len(nodes), errs)
		}
	}
	nodes, errs := ParseLinks(`[{"remarks":"A","outbounds":[{"tag":"proxy","protocol":"trojan","settings":{"servers":[{"address":"h","port":1,"password":"p"}]}},{"protocol":"freedom"}]}]`)
	if len(nodes) != 1 || len(errs) != 0 || nodes[0].Name != "A" || Get(nodes[0].Outbound, "settings.password").String() != "p" || Get(nodes[0].Outbound, "tag").Exists() {
		t.Errorf("%v %v", nodes, errs)
	}
	for _, bad := range []string{"vless://@h:1", "vless://u@h", "ss://x", "vmess://e30=", "trojan://p@h:99999", "hysteria2://"} {
		if _, err := ParseLink(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestStripComments(t *testing.T) {
	out, err := ParseObject([]byte("{\n// c\n\"a\": \"x//y#z\", # t\n/* m\n */ \"b\": [1,2,],\n}"))
	if err != nil || !Equal(out, []byte(`{"a":"x//y#z","b":[1,2]}`)) {
		t.Errorf("%s %v", out, err)
	}
	if _, err := ParseObject([]byte("{\n\"a\": 1\n\"b\": 2}")); err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("line number: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	cfg := []byte(`{"inbounds":[{"protocol":"vless","port":1,"streamSettings":{"network":"ws","wsSettings":{"path":"/","acceptProxyProtocol":true}}},{"protocol":"vless","port":2}],
	"outbounds":[{"tag":"a","protocol":"vless","settings":{"vnext":[{"address":"h","port":443,"users":[{"id":"` + uid + `","encryption":"none"}]}]},"proxySettings":{"tag":"b"}},
	{"tag":"b","protocol":"socks","settings":{"servers":[{"address":"s","port":1080,"users":[{"user":"u","pass":"p"}]}]}}],"custom":{"keep":1}}`)
	out, notes := Normalize(cfg)
	want := []byte(`{"inbounds":[{"tag":"vless","protocol":"vless","port":1,"streamSettings":{"network":"ws","wsSettings":{"path":"/"},"sockopt":{"acceptProxyProtocol":true}}},{"tag":"vless-2","protocol":"vless","port":2}],
	"outbounds":[{"tag":"a","protocol":"vless","settings":{"address":"h","port":443,"id":"` + uid + `","encryption":"none"},"streamSettings":{"sockopt":{"dialerProxy":"b"}}},
	{"tag":"b","protocol":"socks","settings":{"address":"s","port":1080,"user":"u","pass":"p"}}],"custom":{"keep":1}}`)
	if !Equal(out, want) {
		t.Errorf("got %s", out)
	}
	if len(notes) == 0 {
		t.Error("no notes")
	}
	if again, n := Normalize(out); string(again) != string(out) || len(n) != 0 {
		t.Error("not idempotent")
	}
}

func TestValidateChains(t *testing.T) {
	mk := func(a, b string) []byte {
		return []byte(`{"outbounds":[{"tag":"a","streamSettings":{"sockopt":{"dialerProxy":"` + a + `"}}},{"tag":"b","streamSettings":{"sockopt":{"dialerProxy":"` + b + `"}}}]}`)
	}
	if i := Validate(mk("b", "")); len(i) != 0 {
		t.Errorf("valid chain rejected: %v", i)
	}
	if c, _ := Chain(mk("b", ""), "a"); strings.Join(c, ">") != "a>b" {
		t.Errorf("chain %v", c)
	}
	for _, bad := range [][]byte{mk("b", "a"), mk("a", ""), mk("zzz", ""), []byte(`{"outbounds":[{"tag":"a"},{"tag":"a"}]}`), []byte(`{"routing":{"rules":[{"balancerTag":"x"}]}}`)} {
		i := Validate(bad)
		if len(i) == 0 || !i[0].Fatal {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestDiff(t *testing.T) {
	base := `{"log":{"loglevel":"warning"},"inbounds":[{"tag":"i","port":1}],"outbounds":[{"tag":"d","protocol":"freedom"},{"tag":"x","protocol":"blackhole"}],"routing":{"domainStrategy":"AsIs","rules":[]}}`
	cases := []struct{ name, from, to, restart string }{
		{"in port", `"port":1`, `"port":2`, ""},
		{"add out", `"protocol":"blackhole"}`, `"protocol":"blackhole"},{"tag":"n"}`, ""},
		{"edit default", `"tag":"d","protocol":"freedom"`, `"tag":"d","protocol":"freedom","sendThrough":"1.1.1.1"`, ""},
		{"rename default", `"tag":"d"`, `"tag":"q"`, "outbounds.default"},
		{"rule", `"rules":[]`, `"rules":[{"outboundTag":"d"}]`, ""},
		{"balancer", `"rules":[]`, `"rules":[],"balancers":[{"tag":"b"}]`, ""},
		{"strategy", `AsIs`, `IPIfNonMatch`, "routing.domainStrategy"},
		{"log", `warning`, `debug`, "log"},
		{"dns", `"log"`, `"dns":{"servers":["1.1.1.1"]},"log"`, "dns"},
	}
	for _, c := range cases {
		p := Diff([]byte(base), []byte(strings.Replace(base, c.from, c.to, 1)))
		if strings.Join(p.Restart, ",") != c.restart || p.Empty() {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
	if p := Diff([]byte(base), Pretty([]byte(base))); !p.Empty() {
		t.Errorf("formatting only: %+v", p)
	}
}

func TestSharesDoNotAlias(t *testing.T) {
	in := []byte(`{"port":"443","protocol":"vless","settings":{"decryption":"none","clients":[{"id":"1","email":"a"},{"id":"2"},{"id":"3"}]}}`)
	s, err := InboundShares(in, "h", "")
	if err != nil || len(s) != 3 {
		t.Fatal(s, err)
	}
	for i, want := range []string{"1", "2", "3"} {
		if got := Get(s[i].Outbound, "settings.id").String(); got != want {
			t.Errorf("client %d has id %s", i, got)
		}
	}
	if s[0].User != "a" || s[1].User != "#2" {
		t.Errorf("names %q %q", s[0].User, s[1].User)
	}
}

func TestRenameTag(t *testing.T) {
	cfg := []byte(`{"outbounds":[{"tag":"n"},{"tag":"b","streamSettings":{"sockopt":{"dialerProxy":"o"}}}],"routing":{"rules":[{"outboundTag":"o","inboundTag":["o","p"]}]}}`)
	out := RenameTag(cfg, "outbounds", "o", "n")
	if Get(out, "routing.rules.0.outboundTag").String() != "n" || Get(out, "outbounds.1.streamSettings.sockopt.dialerProxy").String() != "n" || Get(out, "routing.rules.0.inboundTag.0").String() != "o" {
		t.Errorf("%s", out)
	}
	out = RenameTag(cfg, "inbounds", "p", "q")
	if Get(out, "routing.rules.0.inboundTag.1").String() != "q" {
		t.Errorf("%s", out)
	}
}

// TestAgainstXray feeds everything we generate to real xray binaries. Set
// XTUI_TEST_XRAY to a list of binaries separated by the OS path separator.
func TestAgainstXray(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("XTUI_TEST_XRAY"))
	if len(bins) == 0 {
		t.Skip("XTUI_TEST_XRAY not set")
	}
	check := func(bin, name string, cfg []byte) {
		t.Helper()
		cfg, _ = Runtime(cfg, "127.0.0.1:18080")
		c := exec.Command(bin, "run", "-test", "-c", "stdin:")
		c.Stdin = strings.NewReader(string(cfg))
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s rejected %s: %s\n%s", filepath.Base(bin), name, out, cfg)
		}
	}
	for _, bin := range bins {
		// Negative control: make sure the binary really validates.
		c := exec.Command(bin, "run", "-test", "-c", "stdin:")
		c.Stdin = strings.NewReader(`{"outbounds":[{"protocol":"nope"}]}`)
		if c.Run() == nil {
			t.Fatalf("%s accepts anything", bin)
		}
		for _, k := range []string{"client", "server", "empty"} {
			check(bin, "template "+k, NewProfile(k))
		}
		for name, l := range links {
			n, err := ParseLink(l)
			if err != nil {
				t.Fatal(err)
			}
			cfg, tag, def := AddOutbound(NewProfile("client"), n.Outbound, "proxy")
			if tag != "proxy" || !def {
				t.Errorf("%s: tag %s default %v", name, tag, def)
			}
			check(bin, "outbound "+name, cfg)
			if Get(n.Outbound, "streamSettings.security").String() == "tls" {
				continue // needs certificate files
			}
			in, _, err := OutboundToInbound(n.Outbound, InboundOptions{Listen: "0.0.0.0"})
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			in = Set(in, "streamSettings.sockopt.acceptProxyProtocol", true)
			cfg, _ = AddInbound(NewProfile("server"), in, name)
			check(bin, "inbound "+name, cfg)
			shares, err := InboundShares(in, "example.com", "")
			if err != nil || len(shares) != 1 {
				t.Errorf("%s shares: %v", name, err)
				continue
			}
			cfg, _, _ = AddOutbound(NewProfile("client"), shares[0].Outbound, "")
			check(bin, "share "+name, cfg)
			link, err := BuildLink("n", shares[0].Outbound)
			if err != nil {
				t.Error(err)
			} else if _, err = ParseLink(link); err != nil {
				t.Errorf("%s: own link rejected: %v", name, err)
			}
		}
	}
}
