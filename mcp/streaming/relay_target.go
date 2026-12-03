package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func allowPrivate(ctx *sdk.AppCtx) bool {
	v, _ := strconv.ParseBool(ctx.Config().Get("destination_allow_private_hosts"))
	return v
}

func parseTarget(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Hostname() == "" || (u.Scheme != "rtmp" && u.Scheme != "rtmps") || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, "\x00\r\n") || strings.Contains(u.Hostname(), "%") {
		return nil, errors.New("invalid RTMP(S) server URL")
	}
	if u.Port() != "" {
		p, e := strconv.Atoi(u.Port())
		if e != nil || p < 1 || p > 65535 {
			return nil, errors.New("invalid destination port")
		}
	}
	return u, nil
}

type relayTarget struct {
	url  *url.URL
	addr string
}

func resolveTarget(ctx context.Context, raw string, private bool) (relayTarget, error) {
	u, err := parseTarget(raw)
	if err != nil {
		return relayTarget{}, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil || len(ips) == 0 {
		return relayTarget{}, errors.New("destination lookup failed")
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		shared := netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
		if ip.IsMulticast() || ip.IsUnspecified() || !private && (!ip.IsGlobalUnicast() || ip.IsPrivate() || shared) {
			return relayTarget{}, errors.New("destination address is prohibited")
		}
	}
	port := u.Port()
	if port == "" {
		port = "1935"
		if u.Scheme == "rtmps" {
			port = "443"
		}
	}
	return relayTarget{u, net.JoinHostPort(ips[0].Unmap().String(), port)}, nil
}

// FFmpeg connects to a one-shot loopback listener. Go owns the outbound socket
// so policy checks and the dial use the same IP, while TLS verifies the original
// hostname and sends it as SNI. Only the RTMP handshake and media cross the pipe.
func (t relayTarget) bridge(ctx context.Context, roots *x509.CertPool) (net.Listener, error) {
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var remote net.Conn
	var err error
	if t.url.Scheme == "rtmps" {
		tlsDialer := tls.Dialer{NetDialer: &dialer, Config: &tls.Config{ServerName: t.url.Hostname(), MinVersion: tls.VersionTLS12, RootCAs: roots}}
		remote, err = tlsDialer.DialContext(ctx, "tcp", t.addr)
	} else {
		remote, err = dialer.DialContext(ctx, "tcp", t.addr)
	}
	if err != nil {
		return nil, errors.New("destination connection failed")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		remote.Close()
		return nil, err
	}
	go func() {
		stop := context.AfterFunc(ctx, func() { listener.Close(); remote.Close() })
		defer stop()
		defer remote.Close()
		local, err := listener.Accept()
		listener.Close()
		if err != nil {
			return
		}
		defer local.Close()
		stopLocal := context.AfterFunc(ctx, func() { local.Close() })
		defer stopLocal()
		done := make(chan struct{})
		go func() { io.Copy(local, remote); local.Close(); close(done) }()
		io.Copy(remote, local)
		remote.Close()
		<-done
	}()
	return listener, nil
}
