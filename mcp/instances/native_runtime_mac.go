package main

import (
	"context"
	"debug/macho"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const macPlatform = "darwin-arm64"
const macRoot = "/Library/Apteva/native"

func macInstallDir(backend, install int64) string {
	return fmt.Sprintf("%s/%d/inst-%d", macRoot, backend, install)
}
func macLabel(backend int64, hash string) string {
	return fmt.Sprintf("com.apteva.native.%d.%s", backend, hash)
}
func matchesNativePlatform(i *Instance, platform string) bool {
	if i != nil && i.Platform == "macos" {
		return platform == macPlatform
	}
	return platform == "linux-amd64" || platform == "linux-arm64"
}

// Only thin executable images. The destination verifies the code signature
// against the actual staged file before allowing a launch.
func validateMacExecutable(file *os.File) error {
	m, err := macho.NewFile(file)
	if err != nil {
		return errors.New("expected a thin macOS Mach-O executable")
	}
	defer m.Close()
	if m.Magic != macho.Magic64 || m.Cpu != macho.CpuArm64 || m.Type != macho.TypeExec {
		return errors.New("expected a 64-bit ARM Mach-O executable")
	}
	text := m.Segment("__TEXT")
	info, err := file.Stat()
	if err != nil || text == nil || text.Prot&4 == 0 || text.Filesz == 0 || text.Offset > uint64(info.Size()) || text.Filesz > uint64(info.Size())-text.Offset {
		return errors.New("invalid Mach-O executable segment")
	}
	mac, signed, entry := false, false, false
	for _, l := range m.Loads {
		raw := l.Raw()
		if len(raw) < 8 {
			return errors.New("invalid Mach-O load command")
		}
		switch m.ByteOrder.Uint32(raw) {
		case 0x32: // LC_BUILD_VERSION, PLATFORM_MACOS
			if len(raw) < 24 || m.ByteOrder.Uint32(raw[8:]) != 1 {
				return errors.New("unsupported Mach-O platform")
			}
			mac = true
		case 0x24:
			mac = len(raw) >= 16 // LC_VERSION_MIN_MACOSX
		case 0x1d: // LC_CODE_SIGNATURE
			if len(raw) >= 16 {
				off, n := m.ByteOrder.Uint32(raw[8:]), m.ByteOrder.Uint32(raw[12:])
				signed = n > 0 && int64(off)+int64(n) <= info.Size()
			}
		case 0x80000028, 0x5:
			entry = true // LC_MAIN or LC_UNIXTHREAD
		}
	}
	if !mac || !signed || !entry {
		return errors.New("macOS executable needs a macOS target, entry point and code signature")
	}
	return nil
}

func macFeatures() map[string]any {
	return map[string]any{"service_manager": "launchd", "executable_format": "mach-o", "snapshots": false, "ingress_upstream": false, "firewall_policies": false, "host_profiles": []string{}, "process_controls": []string{}, "exclusive": true}
}

type macTargetDetails struct {
	OSVersion    string         `json:"os_version"`
	Cores        int            `json:"cpu_cores"`
	MemoryMB     int64          `json:"available_memory_mb"`
	DiskMB       int64          `json:"available_disk_mb"`
	FFmpeg       string         `json:"ffmpeg_path,omitempty"`
	FFprobe      string         `json:"ffprobe_path,omitempty"`
	Capabilities map[string]any `json:"capabilities"`
}

func nativeProbeError(i *Instance, err error) error {
	if i != nil && i.Platform == "macos" {
		return fmt.Errorf("macOS host inspection failed: %w", err)
	}
	return errors.New("target SSH/systemd/gateway validation failed")
}
func macPlacement(i *Instance, r nativeRequest, o nativeOptions) error {
	if i.Platform != "macos" {
		return nil
	}
	if i.Setup == nil || !i.Setup.Verified.Apps || i.Setup.Facts.Architecture != "arm64" {
		return errors.New("enable and verify app hosting on an Apple silicon Mac first")
	}
	if r.Resources != nil && !r.Resources.Process.Empty() {
		return errors.New("macOS does not support systemd process limits")
	}
	if o.Firewall != nil || o.Ingress != nil {
		return errors.New("macOS does not support managed firewall or ingress")
	}
	if r.StateTransfer != nil {
		return errors.New("macOS state transfer is unsupported")
	}
	return nil
}
func checkMacPackage(r nativeRequest, p nativeProbe) error {
	if p.Platform != macPlatform {
		return nil
	}
	if r.Package != nil && (r.Package.ABI != "" || len(r.Package.SystemLibraries) > 0) {
		return errors.New("macOS requires a self-contained executable without Linux ABI or library requirements")
	}
	if spec := r.Manifest.Runtime.Package; spec != nil && (spec.ABI != "" || len(spec.SystemLibraries) > 0 || spec.CGO) {
		return errors.New("macOS requires a self-contained package without Linux ABI or CGO requirements")
	}
	return nil
}

const macPrerequisites = `
test "$(/usr/bin/uname -s)" = Darwin && test "$(/usr/bin/uname -m)" = arm64 || { echo 'Apple silicon required'; exit 1; }
for tool in /bin/launchctl /usr/bin/perl /usr/bin/codesign /usr/bin/plutil /usr/bin/shasum /usr/bin/tar /usr/bin/dscl /usr/bin/vm_stat /usr/sbin/ioreg /usr/sbin/lsof /usr/bin/curl; do
 test -x "$tool" || { echo "Missing $tool"; exit 1; }
done
/usr/bin/perl -MJSON::PP -MDigest::SHA -MFcntl -MFile::Path -e 'exit 0'
`
const macMediaTools = `
for tool in ffmpeg ffprobe; do
 for dir in /opt/homebrew/bin /usr/local/bin /usr/bin; do
  if test -f "$dir/$tool" && test -x "$dir/$tool"; then printf '%s=%s\n' "$tool" "$dir/$tool"; break; fi
 done
done
`
const macAppsSetupScript = setupPrivilegeScript + macPrerequisites + `
$SUDO /bin/launchctl print system >/dev/null
` + macMediaTools

func macToolPath(tool, path string) bool {
	return path == "/opt/homebrew/bin/"+tool || path == "/usr/local/bin/"+tool || path == "/usr/bin/"+tool
}

// Bind each operation to the machine, independent of tunnel address and port.
const macIdentity = `
uuid=$(/usr/sbin/ioreg -rd1 -c IOPlatformExpertDevice | /usr/bin/awk -F '"' '/"IOPlatformUUID"/ {print $4;exit}')
test -n "$uuid"
key=/etc/ssh/ssh_host_ed25519_key.pub
test -s "$key" || key=/etc/ssh/ssh_host_rsa_key.pub
test -s "$key"
identity=$( { printf '%s\n' "$uuid"; /bin/cat "$key"; } | /usr/bin/shasum -a 256 | /usr/bin/awk '{print "darwin-launchd:"$1}')
`

func macProbe(c context.Context, i *Instance, gateway string) (nativeProbe, error) {
	if err := nativeGateway(gateway); err != nil {
		return nativeProbe{}, err
	}
	cmd := `set -eu
export PATH=/usr/bin:/bin:/usr/sbin:/sbin LC_ALL=C
test "$(id -u)" = 0
` + macPrerequisites + macIdentity + `
/bin/launchctl print system >/dev/null
status=$(/usr/bin/curl -q -sS -o /dev/null -w '%{http_code}' --connect-timeout 3 --max-time 5 --proto '=https,http' ` + quoteShellArg(strings.TrimRight(gateway, "/")+"/health") + `)
test "$status" = 200
printf 'host=%s\nversion=%s\ncores=%s\n' "$identity" "$(sw_vers -productVersion)" "$(sysctl -n hw.logicalcpu)"
vm_stat | awk '/page size of/ {s=$8} /^Pages (free|inactive|speculative):/ {n+=$NF} END{printf "memory=%.0f\n", n*s/1048576}'
df -Pk /Library | awk 'NR==2 {printf "disk=%.0f\n",$4*1024}'
` + macMediaTools
	out, err := nativeRun(c, i, cmd)
	if err != nil {
		return nativeProbe{}, errors.New("check Apple silicon, SSH privileges, launchd, system tools and gateway reachability")
	}
	return parseMacProbe(out)
}
func parseMacProbe(out string) (nativeProbe, error) {
	values := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			values[k] = strings.TrimSpace(v)
		}
	}
	host := values["host"]
	cores, _ := strconv.Atoi(values["cores"])
	mem, _ := strconv.ParseInt(values["memory"], 10, 64)
	disk, _ := strconv.ParseInt(values["disk"], 10, 64)
	if !strings.HasPrefix(host, "darwin-launchd:") || !nativeDigest(strings.TrimPrefix(host, "darwin-launchd:")) || !nativeID(values["version"]) || cores <= 0 || mem <= 0 || disk <= 0 {
		return nativeProbe{}, errors.New("invalid macOS identity or capacity")
	}
	for _, k := range []string{"ffmpeg", "ffprobe"} {
		if values[k] != "" && !macToolPath(k, values[k]) {
			return nativeProbe{}, errors.New("invalid macOS media tool path")
		}
	}
	details := &macTargetDetails{OSVersion: values["version"], Cores: cores, MemoryMB: mem, DiskMB: disk >> 20, FFmpeg: values["ffmpeg"], FFprobe: values["ffprobe"], Capabilities: macFeatures()}
	return nativeProbe{Platform: macPlatform, OSID: "macos", HostKey: host, DiskMB: disk >> 20, MemoryMB: mem, StateAvailableBytes: &disk, Mac: details}, nil
}

//go:embed runtime/mac-service.pl
var macService string

//go:embed runtime/mac-launch.pl
var macLaunch string

func macCommand(d nativeRecord, action string, cursor string, limit int) (string, error) {
	// Only controller-generated paths, labels and owner tokens reach the helper.
	var backend int64
	if _, err := fmt.Sscanf(d.DataDir, macRoot+"/%d/", &backend); err != nil || backend <= 0 || d.InstallID <= 0 {
		return "", errors.New("invalid macOS installation")
	}
	base := macInstallDir(backend, d.InstallID)
	hash := nativeHash(fmt.Sprintf("%d:%d:%s", backend, d.InstallID, d.ID))[:32]
	if d.Execution.Platform != macPlatform || d.Artifact.Platform != macPlatform || !nativeDigest(d.Fingerprint) || !nativeID(d.ID) || !nativeFilePath(d.Artifact.Executable) || d.ReleaseDir != base+"/releases/"+hash || d.DataDir != base+"/data" || d.Unit != macLabel(backend, hash) || !strings.HasPrefix(d.Execution.HostKey, "darwin-launchd:") || !nativeDigest(strings.TrimPrefix(d.Execution.HostKey, "darwin-launchd:")) {
		return "", errors.New("invalid macOS deployment identity")
	}
	if len(cursor) > 64 || strings.ContainsAny(cursor, "\r\n\x00") {
		return "", errors.New("invalid log cursor")
	}
	args := map[string]any{"action": action, "base": base, "root": d.ReleaseDir, "unit": d.Unit, "user": "_apt" + nativeHash(base)[:16], "owner": d.Fingerprint, "exe": d.Artifact.Executable, "control": d.ControlPort, "ports": d.Execution.Ports, "limit": min(100, max(1, limit)), "cursor": cursor}
	return `set -eu
export PATH=/usr/bin:/bin:/usr/sbin:/sbin LC_ALL=C
test "$(id -u)" = 0
test "$(uname -s):$(uname -m)" = Darwin:arm64
` + macIdentity + "test \"$identity\" = " + quoteShellArg(d.Execution.HostKey) + "\n/usr/bin/env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin LC_ALL=C /usr/bin/perl -e " + quoteShellArg(macService) + " -- " + quoteShellArg(nativeJSON(args)), nil
}

func macRun(c context.Context, i *Instance, d nativeRecord, action string) error {
	cmd, err := macCommand(d, action, "", 0)
	if err != nil {
		return err
	}
	_, err = nativeRun(c, i, cmd)
	return err
}
func macStart(c context.Context, i *Instance, d nativeRecord, env map[string]string) error {
	cmd, err := macCommand(d, "start", "", 0)
	if err != nil {
		return err
	}
	// Never put app credentials in argv, the launchd plist, or SSH diagnostics.
	input, err := json.Marshal(map[string]any{"env": env, "launcher": macLaunch})
	if err != nil {
		return err
	}
	return nativeRunInput(c, i, cmd, strings.NewReader(string(input)))
}
func macLogs(c context.Context, i *Instance, d nativeRecord, cursor string, limit int) ([]string, string, error) {
	cmd, err := macCommand(d, "logs", cursor, limit)
	if err != nil {
		return nil, "", err
	}
	raw, err := nativeRun(c, i, cmd)
	if err != nil {
		return nil, "", err
	}
	var page struct {
		Lines  []string `json:"lines"`
		Cursor string   `json:"cursor"`
	}
	if err = json.Unmarshal([]byte(raw), &page); err != nil {
		return nil, "", errors.New("invalid macOS log response")
	}
	return page.Lines, page.Cursor, nil
}
