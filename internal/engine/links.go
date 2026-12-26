package engine

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/xconf"
)

// ipEndpoint is what "curl ifconfig.me" talks to. A variable for tests.
var ipEndpoint = "https://ifconfig.me/ip"

type ipCache struct {
	mu sync.Mutex
	m  map[string]ipEntry
}

type ipEntry struct {
	ip string
	at time.Time
}

// publicIP asks ifconfig.me over the given network ("tcp4" or "tcp6"), like
// curl -4 / -6 would. Failures yield "" and are cached briefly.
func (e *Engine) publicIP(ctx context.Context, network string) string {
	e.ip.mu.Lock()
	c, ok := e.ip.m[network]
	e.ip.mu.Unlock()
	if ok && ((c.ip != "" && time.Since(c.at) < 10*time.Minute) || time.Since(c.at) < 20*time.Second) {
		return c.ip
	}
	ip := lookupIP(ctx, network)
	e.ip.mu.Lock()
	defer e.ip.mu.Unlock()
	if e.ip.m == nil {
		e.ip.m = map[string]ipEntry{}
	}
	e.ip.m[network] = ipEntry{ip, time.Now()}
	return ip
}

func lookupIP(ctx context.Context, network string) string {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	d := &net.Dialer{}
	// No proxy: the question is the address of this machine.
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return d.DialContext(ctx, network, addr)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ipEndpoint, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "curl/8.0") // plain text answer
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if resp.StatusCode != http.StatusOK || err != nil || ip.Is4() != (network == "tcp4") {
		return ""
	}
	return ip.String()
}

// certName returns the first usable host name of an inbound's certificate.
func certName(in []byte) string {
	for _, c := range xconf.Get(in, "streamSettings.tlsSettings.certificates").Array() {
		data := []byte(strings.Join(xconf.Strings(c.Get("certificate")), "\n"))
		if f := c.Get("certificateFile").String(); f != "" {
			data, _ = os.ReadFile(f)
		}
		block, _ := pem.Decode(data)
		if block == nil {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		for _, n := range cert.DNSNames {
			if !strings.HasPrefix(n, "*") {
				return n
			}
		}
	}
	return ""
}

// ProfileLinks builds share links for every inbound of a profile.
func (e *Engine) ProfileLinks(ctx context.Context, r api.ID) (api.Links, error) {
	p, _, err := e.withProfile(r.ID)
	if err != nil {
		return api.Links{}, err
	}
	s := e.settings()
	res := api.Links{IPv4: s.IPv4, IPv6: s.IPv6, Inbounds: []api.InboundLinks{}}
	var wg sync.WaitGroup
	if res.IPv4 == "" {
		wg.Go(func() { res.IPv4 = e.publicIP(ctx, "tcp4") })
	}
	if res.IPv6 == "" {
		wg.Go(func() { res.IPv6 = e.publicIP(ctx, "tcp6") })
	}
	wg.Wait()

	for _, in := range xconf.Items(p.Config, "inbounds") {
		il := api.InboundLinks{Tag: xconf.Get(in, "tag").String(), Protocol: xconf.Get(in, "protocol").String()}
		il.Listen = xconf.Get(in, "listen").String()
		if port := xconf.Get(in, "port").String(); port != "" {
			il.Listen += ":" + port
		}
		il.Local = isLocal(xconf.Get(in, "listen").String())
		build := func(addr string, set func(l *api.Link, link string)) error {
			if addr == "" {
				return nil
			}
			shares, err := xconf.InboundShares(in, strings.Trim(addr, "[]"), certName(in))
			if err != nil {
				return err
			}
			for i, sh := range shares {
				if len(il.Users) <= i {
					il.Users = append(il.Users, api.Link{User: sh.User})
				}
				name := p.Name + "-" + il.Tag
				if sh.User != "" {
					name += "-" + sh.User
				}
				link, err := xconf.BuildLink(name, sh.Outbound)
				if err != nil {
					return err
				}
				set(&il.Users[i], link)
			}
			return nil
		}
		err := build(res.IPv4, func(l *api.Link, s string) { l.V4 = s })
		if err == nil {
			err = build(res.IPv6, func(l *api.Link, s string) { l.V6 = s })
		}
		if err == nil && res.IPv4 == "" && res.IPv6 == "" {
			// Still report inbounds that cannot be shared at all as such.
			_, err = xconf.InboundShares(in, "0.0.0.0", "")
		}
		if err != nil {
			il.Error = err.Error()
		}
		res.Inbounds = append(res.Inbounds, il)
	}
	return res, nil
}

func isLocal(listen string) bool {
	if listen == "localhost" || strings.HasPrefix(listen, "/") || strings.HasPrefix(listen, "@") {
		return true
	}
	ip, err := netip.ParseAddr(strings.Trim(listen, "[]"))
	return err == nil && ip.IsLoopback()
}
