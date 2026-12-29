package main

import (
	"context"
	"crypto/tls"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
)

// An operator may supply an approved DNS-over-TLS endpoint (host:port) on
// networks where the system resolver cannot answer MX queries. Never send
// lookups to an external resolver by default or on a negative answer.
func mailDNS() mailResolver {
	endpoint := strings.TrimSpace(os.Getenv("EMAIL_CHECKER_DNS_TLS"))
	if endpoint == "" {
		return net.DefaultResolver
	}
	return &net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&tls.Dialer{}).DialContext(ctx, "tcp", endpoint)
	}}
}

type mailRoute struct {
	host string
	ips  []net.IP
}

type mailRoutes struct {
	targets    []mailRoute
	status     string
	incomplete bool
}

const maxMXHosts = 10

func (v localVerifier) resolveMailRoutes(ctx context.Context, domain string) mailRoutes {
	mxs, err := v.resolver.LookupMX(ctx, domain+".")
	if err != nil && !dnsNotFound(err) && len(mxs) == 0 {
		return mailRoutes{status: "dns_error"}
	}
	result := mailRoutes{status: "mx", incomplete: err != nil && !dnsNotFound(err)}
	prefs := make(map[string]uint16)
	if len(mxs) == 0 {
		// A/AAAA fallback is only valid for a domain without explicit MX.
		prefs[domain] = 0
		result.status = "implicit_mx"
	}
	for _, mx := range mxs {
		if mx == nil {
			result.incomplete = true
			continue
		}
		if mx.Host == "." && mx.Pref == 0 && len(mxs) == 1 && err == nil {
			return mailRoutes{status: "null_mx"}
		}
		host := strings.ToLower(strings.TrimSuffix(mx.Host, "."))
		if !validMailHost(host) {
			result.incomplete = true
			continue
		}
		if prev, seen := prefs[host]; !seen || mx.Pref < prev {
			prefs[host] = mx.Pref
		}
	}
	for host := range prefs {
		result.targets = append(result.targets, mailRoute{host: host})
	}
	sort.Slice(result.targets, func(i, j int) bool {
		a, b := result.targets[i].host, result.targets[j].host
		if prefs[a] == prefs[b] {
			return a < b
		}
		return prefs[a] < prefs[b]
	})
	if len(result.targets) > maxMXHosts {
		result.incomplete = true
		result.targets = result.targets[:maxMXHosts]
	}

	// A published MX record alone doesn't imply a route. Resolve its addresses
	// once, in parallel within the DNS budget, and pin the SMTP dial to them.
	var wg sync.WaitGroup
	failed := make([]bool, len(result.targets))
	for i := range result.targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			route := &result.targets[i]
			ips, err := v.resolver.LookupIPAddr(ctx, route.host+".")
			failed[i] = err != nil && !dnsNotFound(err)
			for _, address := range ips {
				ip := address.IP
				v4 := ip.To4()
				shared := v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
				if !ip.IsGlobalUnicast() || ip.IsPrivate() || shared || address.Zone != "" {
					failed[i] = true
					continue
				}
				route.ips = append(route.ips, ip)
			}
		}()
	}
	wg.Wait()
	usable := result.targets[:0]
	for i, route := range result.targets {
		if failed[i] {
			result.incomplete = true
		}
		if len(route.ips) > 0 {
			usable = append(usable, route)
		}
	}
	result.targets = usable
	if len(usable) == 0 {
		result.status = "no_mail_server"
		if result.incomplete || ctx.Err() != nil {
			result.status = "dns_error"
		}
	}
	return result
}
