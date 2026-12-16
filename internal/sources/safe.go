package sources

import (
	"context"
	"errors"
	"golang.org/x/net/publicsuffix"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func SafeIP(ip net.IP) bool {
	v := ip.To4()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !(v != nil && (v[0] == 0 || v[0] >= 240 || v[0] == 100 && v[1]&192 == 64))
}

func SameDomain(raw, target string) bool {
	a, e := url.Parse(raw)
	if e != nil {
		return false
	}
	b, e := url.Parse(target)
	if e != nil {
		return false
	}
	x, y := strings.ToLower(a.Hostname()), strings.ToLower(b.Hostname())
	if x == "" || y == "" {
		return false
	}
	if x == y {
		return true
	}
	p, e := publicsuffix.EffectiveTLDPlusOne(x)
	q, f := publicsuffix.EffectiveTLDPlusOne(y)
	return e == nil && f == nil && p == q
}

func safeDial(ctx context.Context, network, addr string) (net.Conn, error) {
	h, p, e := net.SplitHostPort(addr)
	if e != nil {
		return nil, e
	}
	ips, e := net.DefaultResolver.LookupIPAddr(ctx, h)
	if e != nil {
		return nil, e
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range ips {
		if !SafeIP(ip.IP) {
			continue
		}
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), p))
		if e == nil {
			return c, nil
		}
	}
	return nil, errors.New("no reachable public IP")
}

var mediaClient = &http.Client{Timeout: 45 * time.Second, Transport: &http.Transport{DialContext: safeDial, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("redirect limit")
	}
	if !SameDomain(via[0].URL.String(), r.URL.String()) {
		r.Header.Del("Cookie")
	}
	_, e := IsSafeExternalURL(r.URL.String())
	return e
}}

func FetchMedia(req *http.Request) (*http.Response, error) {
	if _, e := IsSafeExternalURL(req.URL.String()); e != nil {
		return nil, e
	}
	return mediaClient.Do(req)
}
