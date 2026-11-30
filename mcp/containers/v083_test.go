package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runBootstrapWithStubs runs the remote Docker setup script with PATH holding
// only stub commands. installs maps an apt package to whether installing it
// provides the docker command.
func runBootstrapWithStubs(t *testing.T, dockerPresent bool, dockerWorks bool, installs map[string]bool) (string, string, error) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "apt.log")
	dockerStub := "#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2\nexit 1\n"
	if dockerWorks {
		dockerStub = "#!/bin/sh\nexit 0\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "docker.stub"), []byte(dockerStub), 0o755); err != nil {
		t.Fatal(err)
	}
	provides := ""
	for pkg, gives := range installs {
		if gives {
			provides += " " + pkg
		}
	}
	stubs := map[string]string{
		"id":        "#!/bin/sh\necho 0\n",
		"systemctl": "#!/bin/sh\nexit 0\n",
		"env":       "#!/bin/sh\nwhile [ \"${1#*=}\" != \"$1\" ]; do export \"$1\"; shift; done\nexec \"$@\"\n",
		"tail":      "#!/bin/sh\nexec /usr/bin/tail \"$@\"\n",
		"apt-get": "#!/bin/sh\necho \"$*\" >> " + shellQuote(logFile) + "\n" +
			"[ \"$1\" = install ] || exit 0\npkg=\"$3\"\n" +
			"case \"$pkg\" in docker.io) ;; *) case \"" + provides + " \" in *\" $pkg \"*) ;; *) echo \"E: Unable to locate package $pkg\" >&2; exit 100;; esac;; esac\n" +
			"case \"" + provides + " \" in *\" $pkg \"*) /bin/cp " + shellQuote(filepath.Join(dir, "docker.stub")) + " " + shellQuote(filepath.Join(dir, "docker")) + ";; esac\n",
	}
	if dockerPresent {
		stubs["docker"] = dockerStub
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", remoteDockerBootstrapScript)
	cmd.Env = []string{"PATH=" + dir}
	out, err := cmd.CombinedOutput()
	apt, _ := os.ReadFile(logFile)
	return string(out), string(apt), err
}

func TestBootstrapInstallsDockerCLIWhenDockerIOLacksIt(t *testing.T) {
	// Debian 13 with Install-Recommends off: docker.io is the daemon only.
	out, apt, err := runBootstrapWithStubs(t, false, true, map[string]bool{"docker.io": false, "docker-cli": true})
	if err != nil {
		t.Fatalf("bootstrap failed: %v\n%s", err, out)
	}
	if !strings.Contains(apt, "install -y docker.io") || !strings.Contains(apt, "install -y docker-cli") {
		t.Fatalf("apt calls:\n%s", apt)
	}
}

func TestBootstrapSkipsDockerCLIWhenDockerIOHasIt(t *testing.T) {
	// Debian 12 / Ubuntu 24.04: the CLI is inside docker.io, no docker-cli package.
	out, apt, err := runBootstrapWithStubs(t, false, true, map[string]bool{"docker.io": true})
	if err != nil {
		t.Fatalf("bootstrap failed: %v\n%s", err, out)
	}
	if strings.Contains(apt, "docker-cli") {
		t.Fatalf("installed docker-cli although docker.io has the CLI:\n%s", apt)
	}
}

func TestBootstrapExplainsMissingCLI(t *testing.T) {
	out, _, err := runBootstrapWithStubs(t, false, true, map[string]bool{"docker.io": false})
	if err == nil {
		t.Fatal("bootstrap succeeded without a docker command")
	}
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 127 {
		t.Fatalf("bare 127 again:\n%s", out)
	}
	if !strings.Contains(out, "Unable to locate package docker-cli") && !strings.Contains(out, "docker CLI missing after install") {
		t.Fatalf("output does not say why:\n%s", out)
	}
}

func TestBootstrapExplainsBrokenDaemon(t *testing.T) {
	out, apt, err := runBootstrapWithStubs(t, true, false, nil)
	if err == nil || !strings.Contains(out, "docker is installed but not working") || !strings.Contains(out, "Cannot connect to the Docker daemon") {
		t.Fatalf("err=%v output:\n%s", err, out)
	}
	if apt != "" {
		t.Fatalf("reinstalled although docker exists:\n%s", apt)
	}
}
