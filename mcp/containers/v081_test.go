package main

import "testing"

func TestWorkloadURLsFollowTheBindAddress(t *testing.T) {
	health := RunSpec{HealthPath: "/health"}
	for name, c := range map[string]struct {
		remote       bool
		remoteHost   string
		ports        []PortSpec
		spec         RunSpec
		public, hURL string
	}{
		"remote private bind":       {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "10.8.0.2", HostPort: 3000, ContainerPort: 80}}, health, "http://10.8.0.2:3000", "http://10.8.0.2:3000/health"},
		"remote wildcard":           {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 3000, ContainerPort: 80}}, health, "http://203.0.113.7:3000", "http://203.0.113.7:3000/health"},
		"remote ipv6 wildcard":      {true, "[2001:db8::7]", []PortSpec{{Protocol: "tcp", BindAddr: "[::]", HostPort: 3000, ContainerPort: 80}}, RunSpec{}, "http://[2001:db8::7]:3000", ""},
		"remote ipv6 private":       {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "[fd00::2]", HostPort: 3000, ContainerPort: 80}}, RunSpec{}, "http://[fd00::2]:3000", ""},
		"remote loopback":           {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 3000, ContainerPort: 80}}, health, "", ""},
		"remote host unknown":       {true, "", []PortSpec{{Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 3000, ContainerPort: 80}}, RunSpec{}, "", ""},
		"local loopback":            {false, "", []PortSpec{{Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 3000, ContainerPort: 80}}, health, "http://127.0.0.1:3000", "http://127.0.0.1:3000/health"},
		"local wildcard":            {false, "", []PortSpec{{Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 3000, ContainerPort: 80}}, RunSpec{}, "http://127.0.0.1:3000", ""},
		"port not published yet":    {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "10.8.0.2", ContainerPort: 80}}, health, "", ""},
		"udp only":                  {false, "", []PortSpec{{Protocol: "udp", BindAddr: "127.0.0.1", HostPort: 53, ContainerPort: 53}}, RunSpec{}, "", ""},
		"health disabled":           {false, "", []PortSpec{{Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 3000, ContainerPort: 80}}, RunSpec{HealthPath: "/h", DisableHealthCheck: true}, "http://127.0.0.1:3000", ""},
		"health on second port":     {true, "203.0.113.7", []PortSpec{{Protocol: "tcp", BindAddr: "0.0.0.0", HostPort: 3000, ContainerPort: 80}, {Protocol: "tcp", BindAddr: "10.8.0.2", HostPort: 3001, ContainerPort: 9000}}, RunSpec{HealthPath: "/ready", HealthPort: 9000, HealthScheme: "https"}, "http://203.0.113.7:3000", "https://10.8.0.2:3001/ready"},
		"health port not published": {false, "", []PortSpec{{Protocol: "tcp", BindAddr: "127.0.0.1", HostPort: 3000, ContainerPort: 80}}, RunSpec{HealthPath: "/ready", HealthPort: 9000}, "http://127.0.0.1:3000", ""},
	} {
		public, hURL := workloadURLs(c.remote, c.remoteHost, c.ports, c.spec)
		if public != c.public || hURL != c.hURL {
			t.Errorf("%s: got %q %q, want %q %q", name, public, hURL, c.public, c.hURL)
		}
	}
}

func TestPortsChanged(t *testing.T) {
	a := []PortSpec{{HostPort: 1}, {HostPort: 2}}
	if portsChanged(a, []PortSpec{{HostPort: 1}, {HostPort: 2}}) || !portsChanged(a, []PortSpec{{HostPort: 1}, {HostPort: 3}}) || !portsChanged(a, a[:1]) {
		t.Fatal("portsChanged")
	}
}
