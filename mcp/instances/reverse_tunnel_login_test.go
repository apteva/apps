package main

import (
	"os/exec"
	"strings"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

// The checks follow sshd: DenyUsers, AllowUsers, DenyGroups, AllowGroups,
// "*" and "?" wildcards, no negation, and every entry counted.
func TestReverseTunnelLoginCheck(t *testing.T) {
	const tunnelGroups = "GROUPS apteva-tunnel\n"
	cases := []struct {
		name, head string
		refused    string // substring of the error; "" means allowed
		note       string // substring of the note; "" means no note
	}{
		{"nothing configured", tunnelGroups, "", ""},
		{"AllowUsers root", "WARNING allowusers root\n" + tunnelGroups, "AllowUsers root", ""},
		{"AllowUsers root apteva-tunnel", "WARNING allowusers root\nWARNING allowusers apteva-tunnel\n" + tunnelGroups, "", ""},
		{"host-pinned entries, tunnel second", "WARNING allowusers root@83.44.223.181\nWARNING allowusers apteva-tunnel@83.44.223.181\n" + tunnelGroups, "", "from 83.44.223.181"},
		{"pinned and open entries", "WARNING allowusers apteva-tunnel@10.0.0.1\nWARNING allowusers apteva-tunnel\n" + tunnelGroups, "", ""},
		{"star wildcard", "WARNING allowusers apteva-*\n" + tunnelGroups, "", ""},
		{"question-mark wildcard", "WARNING allowusers apteva?tunnel\n" + tunnelGroups, "", ""},
		{"question mark needs one character", "WARNING allowusers apteva-tunnel?\n" + tunnelGroups, "AllowUsers", ""},
		// sshd has no negation in AllowUsers: the entry is one literal name
		// that matches nobody.
		{"no negation", "WARNING allowusers !apteva-tunnel,*\n" + tunnelGroups, "AllowUsers !apteva-tunnel,*", ""},
		{"AllowGroups admins", "WARNING allowgroups admins\n" + tunnelGroups, "AllowGroups admins", ""},
		{"AllowGroups apteva-tunnel", "WARNING allowgroups admins\nWARNING allowgroups apteva-tunnel\n" + tunnelGroups, "", ""},
		{"AllowGroups wildcard", "WARNING allowgroups apteva-*\n" + tunnelGroups, "", ""},
		{"DenyUsers apteva-tunnel", "WARNING denyusers apteva-tunnel\n" + tunnelGroups, "DenyUsers apteva-tunnel", ""},
		{"DenyUsers wins over AllowUsers", "WARNING allowusers *\nWARNING denyusers apteva-*\n" + tunnelGroups, "DenyUsers apteva-*", ""},
		// A deny limited to some hosts only blocks machines connecting from
		// there: a note, not a refusal. Only "*" covers every address.
		{"DenyUsers one IP for everyone", "WARNING denyusers *@188.241.241.250\n" + tunnelGroups, "", "from 188.241.241.250"},
		{"DenyUsers CIDR for the account", "WARNING denyusers apteva-tunnel@10.0.0.0/8\n" + tunnelGroups, "", "from 10.0.0.0/8"},
		{"DenyUsers *", "WARNING denyusers *\n" + tunnelGroups, "DenyUsers *", ""},
		{"DenyUsers *@*", "WARNING denyusers *@*\n" + tunnelGroups, "DenyUsers *@*", ""},
		{"DenyUsers other account on a host", "WARNING denyusers root@1.2.3.4\n" + tunnelGroups, "", ""},
		{"AllowUsers account@*", "WARNING allowusers apteva-tunnel@*\n" + tunnelGroups, "", ""},
		{"DenyUsers other account", "WARNING denyusers root\n" + tunnelGroups, "", ""},
		{"DenyGroups", "WARNING denygroups apteva-tunnel\n" + tunnelGroups, "DenyGroups apteva-tunnel", ""},
		{"no groups reported", "WARNING allowgroups apteva-tunnel\nGROUPS\n", "AllowGroups", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			note, err := reverseTunnelLoginCheck(c.head)
			switch {
			case c.refused == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused) || !strings.Contains(err.Error(), "allow it before using reverse tunnels")):
				t.Fatalf("err = %v, want %q", err, c.refused)
			case c.note == "" && note != "":
				t.Fatalf("unexpected note %q", note)
			case c.note != "" && !strings.Contains(note, c.note):
				t.Fatalf("note = %q, want %q", note, c.note)
			}
		})
	}
}

// The setup script's report lines, run against sshd -T output with several
// entries per directive: every entry comes out with its prefix.
func TestReverseTunnelSetupReportsEveryEntry(t *testing.T) {
	script := reverseTunnelServerSetupScript()
	start := strings.Index(script, "for directive in allowusers")
	end := strings.Index(script, "echo HOSTKEYS")
	if start < 0 || end < start {
		t.Fatal("login report not found in setup script")
	}
	effective := "port 22\nallowusers root@83.44.223.181\nallowusers apteva-tunnel@83.44.223.181\nallowgroups admins\npermittty no\n"
	cmd := exec.Command("/bin/sh", "-c", "user=root\neffective='"+effective+"'\n"+script[start:end])
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, want := range []string{"WARNING allowusers root@83.44.223.181\n", "WARNING allowusers apteva-tunnel@83.44.223.181\n", "WARNING allowgroups admins\n", "GROUPS "} {
		if !strings.Contains(got, want) {
			t.Fatalf("report missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "permittty") || strings.Contains(got, "denyusers") {
		t.Fatalf("report includes other settings:\n%s", got)
	}
}

// Registration refuses a server that keeps the tunnel account out, and
// passes the source-address note on when sshd pins the account to hosts.
func TestReverseTunnelRegistrationReportsLoginRestrictions(t *testing.T) {
	server := useFakeTunnelServer(t)
	ctx := newInstancesTestCtx(t, "apteva.yaml", tk.WithPlatform(&onboardingPlatform{}))
	if err := ensureLocalInstance(ctx.AppDB()); err != nil {
		t.Fatal(err)
	}
	server.head = "WARNING allowusers root\nGROUPS apteva-tunnel\n"
	if _, err := registerHost(ctx, map[string]any{"name": "Blocked", "ssh_user": "root", "connect": "reverse_tunnel", "platform": "linux", "setup": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "AllowUsers root") {
		t.Fatalf("err = %v", err)
	}

	server.head = "WARNING allowusers root@83.44.223.181\nWARNING allowusers apteva-tunnel@83.44.223.181\nWARNING denyusers *@188.241.241.250\nGROUPS apteva-tunnel\n"
	_, auth := registerTunnel(t, ctx, "apteva-pi3")
	note, _ := auth["tunnel_source_note"].(string)
	if !strings.Contains(note, "83.44.223.181") || !strings.Contains(note, "188.241.241.250") || auth["command"] == "" {
		t.Fatalf("authorization %+v", auth)
	}

	server.head = "GROUPS apteva-tunnel\n"
	_, auth = registerTunnel(t, ctx, "Open")
	if _, ok := auth["tunnel_source_note"]; ok {
		t.Fatalf("note without a host restriction: %+v", auth)
	}
}

// Prod's sshd: the account is only admitted from one address and one other
// address is blocked for everyone. Both rules reach instance_register as one
// note.
func TestReverseTunnelLoginCheckCombinesNotes(t *testing.T) {
	head := "WARNING allowusers root@83.44.223.181\nWARNING allowusers apteva-tunnel@83.44.223.181\nWARNING denyusers *@188.241.241.250\nGROUPS apteva-tunnel\n"
	note, err := reverseTunnelLoginCheck(head)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"only accepts the apteva-tunnel account from 83.44.223.181", "DenyUsers blocks the apteva-tunnel account from 188.241.241.250"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note %q missing %q", note, want)
		}
	}
}
