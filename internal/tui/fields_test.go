package tui

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

func testApp() *app { return &app{t: newTheme(true), w: 100, h: 30} }

func writeCert(t *testing.T) (cert, key string) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "x"}, DNSNames: []string{"a.example.com"}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	kd, _ := x509.MarshalPKCS8PrivateKey(k)
	cert, key = filepath.Join(t.TempDir(), "c.pem"), filepath.Join(t.TempDir(), "k.pem")
	_ = os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600)
	return
}

// forms builds every protocol, transport and security combination reachable
// through the forms, by operating the form fields themselves.
func forms(t *testing.T, each func(name string, inbound bool, f *form)) {
	a := testApp()
	cert, key := writeCert(t)
	set := func(f *form, path, v string) {
		for _, fl := range f.fields(f.doc) {
			if fl.path == path {
				f.apply(fl, v)
				return
			}
		}
		t.Fatalf("no field %s", path)
	}
	choose := func(f *form, label, v string) bool {
		for _, fl := range f.fields(f.doc) {
			if fl.label == label && fl.kind == kChoice {
				if !slices.Contains(fl.opts, v) {
					return false
				}
				f.apply(fl, v)
				return true
			}
		}
		return false
	}
	for _, inbound := range []bool{true, false} {
		protos := outProtocols
		if inbound {
			protos = inProtocols
		}
		for _, proto := range protos {
			for _, network := range []string{"raw", "xhttp", "ws", "httpupgrade", "grpc", "mkcp", "hysteria"} {
				for _, sec := range []string{"none", "tls", "reality"} {
					var f *form
					base := []byte(`{"tag":"x","protocol":"","settings":{}}`)
					if inbound {
						f = a.inboundForm("t", []byte(`{"tag":"x","listen":"0.0.0.0","port":443,"protocol":"","settings":{}}`), nil)
					} else {
						f = a.outboundForm("t", base, []byte(`{"outbounds":[]}`), nil)
					}
					set(f, "protocol", proto)
					hasStream := choose(f, "Transport", network)
					if hasStream && !choose(f, "Security", sec) {
						continue
					}
					if !hasStream && (network != "raw" || sec != "none") {
						continue
					}
					get := func(p string) string { return xconf.Get(f.doc, p).String() }
					if !inbound && xconf.IsProxy(proto) {
						set(f, "settings.address", "10.0.0.1") // plaintext is only allowed to private addresses
						switch proto {
						case "vless", "vmess":
							set(f, "settings.id", xconf.NewUUID())
						case "trojan":
							set(f, "settings.password", "p")
						case "shadowsocks":
							set(f, "settings.password", xconf.NewSSPassword(get("settings.method")))
						}
					}
					if proto == "dokodemo-door" {
						set(f, "settings.address", "10.0.0.1")
						set(f, "settings.port", "80")
					}
					if proto == "http" && inbound {
						set(f, opt+"acceptProxyProtocol", "true")
					}
					if security(f.doc) == "tls" && inbound {
						set(f, tls+"certificates.0.certificateFile", cert)
						set(f, tls+"certificates.0.keyFile", key)
					}
					if security(f.doc) == "reality" {
						if inbound {
							set(f, rea+"target", "www.example.com:443")
							set(f, rea+"serverNames", "www.example.com\nexample.com")
						} else {
							_, pub := xconf.NewX25519()
							set(f, rea+"serverName", "www.example.com")
							set(f, rea+"publicKey", pub)
						}
					}
					each(fmt.Sprintf("in=%v %s/%s/%s", inbound, proto, network, sec), inbound, f)
				}
			}
		}
	}
}

func TestFormsRender(t *testing.T) {
	defer i18n.Set("en")
	n := 0
	forms(t, func(name string, _ bool, f *form) {
		n++
		for _, lang := range i18n.Languages {
			i18n.Set(lang)
			for i := range f.rows() {
				f.l.cur = i
				v := f.View(100, 24)
				lines := strings.Split(v, "\n")
				if len(lines) != 24 {
					t.Fatalf("%s row %d: %d lines", name, i, len(lines))
				}
				for _, l := range lines {
					if w := ansi.StringWidth(l); w > 100 {
						t.Fatalf("%s row %d: %d cells wide: %q", name, i, w, ansi.Strip(l))
					}
				}
			}
			i18n.Set("en")
		}
	})
	if n < 40 {
		t.Errorf("only %d combinations", n)
	}
}

func TestFormsAgainstXray(t *testing.T) {
	bins := filepath.SplitList(os.Getenv("XTUI_TEST_XRAY"))
	if len(bins) == 0 {
		t.Skip("XTUI_TEST_XRAY not set")
	}
	n := 0
	forms(t, func(name string, inbound bool, f *form) {
		if strings.Contains(name, "dns/") && inbound {
			return
		}
		n++
		side := "outbounds"
		if inbound {
			side = "inbounds"
		}
		cfg, _ := xconf.Runtime(xconf.SetItems([]byte(`{}`), side, [][]byte{f.doc}), "127.0.0.1:18080")
		for _, bin := range bins {
			if strings.Contains(bin, "old") && inbound && strings.Contains(name, "hysteria") {
				continue // the hysteria inbound is newer than that version
			}
			c := exec.Command(bin, "run", "-test", "-c", "stdin:")
			c.Stdin = strings.NewReader(string(cfg))
			if out, err := c.CombinedOutput(); err != nil {
				l := strings.Split(strings.TrimSpace(string(out)), "\n")
				t.Errorf("%s %s: %s", filepath.Base(bin), name, l[len(l)-1])
			}
		}
		// Every shareable inbound must also produce a working client.
		if !inbound || strings.Contains(name, " http/") || strings.Contains(name, "dokodemo") {
			return
		}
		shares, err := xconf.InboundShares(f.doc, "10.0.0.1", "a.example.com")
		if strings.Contains(name, "socks") || err == nil {
			if len(shares) == 0 {
				t.Errorf("%s: no shares: %v", name, err)
				return
			}
			link, err := xconf.BuildLink("n", shares[0].Outbound)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			node, err := xconf.ParseLink(link)
			if err != nil {
				t.Errorf("%s: %s: %v", name, link, err)
				return
			}
			cfg, _ := xconf.Runtime(xconf.SetItems([]byte(`{}`), "outbounds", [][]byte{node.Outbound}), "127.0.0.1:18080")
			c := exec.Command(bins[0], "run", "-test", "-c", "stdin:")
			c.Stdin = strings.NewReader(string(cfg))
			if out, err := c.CombinedOutput(); err != nil {
				l := strings.Split(strings.TrimSpace(string(out)), "\n")
				t.Errorf("client of %s: %s\n%s", name, l[len(l)-1], link)
			}
		} else {
			t.Errorf("%s: %v", name, err)
		}
	})
	t.Logf("%d combinations", n)
}

// TestEditingKeepsUnknownFields opens and accepts a form without changes.
func TestEditingKeepsUnknownFields(t *testing.T) {
	doc := []byte(`{"tag":"x","protocol":"vless","port":"443,8443","listen":"::","settings":{"users":[{"id":"1","custom":true}],"decryption":"none","fallbacks":[{"dest":80}]},"streamSettings":{"network":"xhttp","xhttpSettings":{"path":"/","extra":{"a":1}},"sockopt":{"tcpFastOpen":true}}}`)
	f := testApp().inboundForm("t", doc, nil)
	for _, fl := range f.fields(doc) {
		if fl.kind == kHead || fl.kind == kInfo || fl.kind == kOpen {
			continue
		}
		v := fl.value(doc)
		if fl.kind == kToggle && v == "" {
			continue
		}
		if fl.kind == kChoice && !slices.Contains(fl.opts, v) {
			t.Errorf("%s: value %q is not among the options", fl.label, v)
		}
		if got := fl.store(doc, v); !xconf.Equal(got, doc) {
			t.Errorf("%s: storing the same value changes the document: %s", fl.label, got)
		}
	}
}
