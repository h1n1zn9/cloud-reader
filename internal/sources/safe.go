package sources

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

var _, nat64Net, _ = net.ParseCIDR("64:ff9b::/96")

var _, localNAT64, _ = net.ParseCIDR("64:ff9b:1::/48")
var _, sixToFour, _ = net.ParseCIDR("2002::/16")
var _, teredo, _ = net.ParseCIDR("2001::/32")

func SafeIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if v := ip.To4(); v != nil {
		return !(v[0] == 0 ||
			v[0] >= 240 ||
			(v[0] == 100 && v[1]&192 == 64) ||
			(v[0] == 192 && v[1] == 0 && v[2] == 0) ||
			(v[0] == 198 && v[1]&254 == 18))
	}
	return !nat64Net.Contains(ip) && !localNAT64.Contains(ip) && !sixToFour.Contains(ip) && !teredo.Contains(ip)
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

// NewSafeHTTPClient returns an HTTP client pinned to public IPs with redirect SSRF checks.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         safeDial,
			IdleConnTimeout:     60 * time.Second,
			MaxIdleConns:        16,
			MaxIdleConnsPerHost: 8,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   true,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("redirect limit")
			}
			if !SameDomain(via[0].URL.String(), r.URL.String()) {
				r.Header.Del("Cookie")
				r.Header.Del("Authorization")
			}
			_, e := IsSafeExternalURL(r.URL.String())
			return e
		},
	}
}

var mediaClient = NewSafeHTTPClient(45 * time.Second)

func FetchMedia(req *http.Request) (*http.Response, error) {
	if _, e := IsSafeExternalURL(req.URL.String()); e != nil {
		return nil, e
	}
	return mediaClient.Do(req)
}
