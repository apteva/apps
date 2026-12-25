package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Values passed as `docker run -e KEY=value` are visible to every user of the
// machine in its process list. Creates pass them in private files instead.

// privateEnvCreator creates a container without env values in its arguments.
type privateEnvCreator interface {
	createPrivately(ctx context.Context, env map[string]string, args []string) (string, error)
}

// maxEnvFileLine stays below the line limit of Docker's --env-file reader.
const maxEnvFileLine = 60 << 10

// splitPrivateEnv replaces the env values in docker run/create args.
// Most go in an --env-file. That format cannot hold line breaks, so those
// values are exported to the docker command, which copies them with -e KEY.
func splitPrivateEnv(env map[string]string, args []string) (clean []string, file string, exported map[string]string) {
	exported = map[string]string{}
	var lines strings.Builder
	useFile := map[string]bool{}
	for _, key := range envKeys(env) {
		value := env[key]
		switch {
		case !strings.ContainsAny(value, "\r\n") && len(key)+len(value) < maxEnvFileLine && utf8.ValidString(value):
			useFile[key] = true
			lines.WriteString(key + "=" + value + "\n")
		case !affectsDockerCLI(key):
			exported[key] = value
		}
	}
	clean = make([]string, 0, len(args)+2)
	fileAdded := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return append(clean, args[i:]...), lines.String(), exported
		}
		if args[i] == "-e" && i+1 < len(args) {
			key, value, _ := strings.Cut(args[i+1], "=")
			if current, ok := env[key]; ok && current == value {
				if useFile[key] {
					if !fileAdded {
						clean = append(clean, "--env-file", envFilePlaceholder)
						fileAdded = true
					}
					i++
					continue
				}
				if _, ok := exported[key]; ok {
					clean = append(clean, "-e", key)
					i++
					continue
				}
			}
		}
		clean = append(clean, args[i])
	}
	return clean, lines.String(), exported
}

const envFilePlaceholder = "\x00env-file"

// affectsDockerCLI reports names that would change the docker command itself
// (or its shell) if exported to it.
func affectsDockerCLI(key string) bool {
	switch key {
	case "PATH", "HOME", "IFS", "ENV", "TMPDIR", "SHELL", "PWD", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
		return true
	}
	for _, prefix := range []string{"DOCKER_", "LD_", "DYLD_", "GO", "SSL_", "BASH_", "XDG_"} {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func withEnvFile(args []string, path string) []string {
	out := append([]string(nil), args...)
	for i := range out {
		if out[i] == envFilePlaceholder {
			out[i] = path
		}
	}
	return out
}

func (d LocalDocker) createPrivately(ctx context.Context, env map[string]string, args []string) (string, error) {
	if len(env) == 0 {
		return docker(ctx, args...)
	}
	clean, file, exported := splitPrivateEnv(env, args)
	dir, err := os.MkdirTemp("", "apteva-containers-env-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "env")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		return "", err
	}
	extra := make([]string, 0, len(exported))
	for _, key := range envKeys(exported) {
		extra = append(extra, key+"="+exported[key])
	}
	return dockerRun(ctx, nil, extra, maxDockerOutputBytes, withEnvFile(clean, path)...)
}

func (d *RemoteDocker) createPrivately(ctx context.Context, env map[string]string, args []string) (string, error) {
	if len(env) == 0 {
		return d.remoteDocker(ctx, 300, args...)
	}
	if err := d.ensureDocker(ctx); err != nil {
		return "", err
	}
	dir, cleanup, err := d.remoteTempDir(ctx, "env")
	if err != nil {
		return "", err
	}
	defer cleanup()
	clean, file, exported := splitPrivateEnv(env, args)
	if err := d.uploadFile(dir+"/env", []byte(file)); err != nil {
		return "", err
	}
	clean = withEnvFile(clean, dir+"/env")
	cmd := shellJoin(append([]string{"docker"}, clean...)...)
	if len(exported) > 0 {
		if err := d.uploadFile(dir+"/exports", []byte(remoteEnvScript(exported))); err != nil {
			return "", err
		}
		cmd = ". " + shellQuote(dir+"/exports") + " && " + cmd
	}
	out, _, err := d.runRemote(ctx, cmd, 300)
	if err != nil {
		return out, formatDockerError(clean, err.Error())
	}
	return out, nil
}
