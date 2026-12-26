package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/xconf"
)

func fail(code, format string, a ...any) *api.Error {
	return &api.Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// findXray locates the xray binary: the configured path, next to our own
// executable, PATH, then well-known install locations.
func findXray(configured string) (string, error) {
	name := "xray"
	if runtime.GOOS == "windows" {
		name = "xray.exe"
	}
	isFile := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && !st.IsDir()
	}
	if configured != "" {
		if st, err := os.Stat(configured); err == nil && st.IsDir() {
			configured = filepath.Join(configured, name)
		}
		if !isFile(configured) {
			return "", fail(api.ErrXrayMissing, "xray not found at %s", configured)
		}
		return configured, nil
	}
	if self, err := os.Executable(); err == nil {
		if p := filepath.Join(filepath.Dir(self), name); isFile(p) {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		if p, err = filepath.Abs(p); err == nil {
			return p, nil
		}
	}
	for _, p := range []string{"/usr/local/bin/xray", "/usr/bin/xray", "/opt/xray/xray", "/opt/homebrew/bin/xray",
		filepath.Join(os.Getenv("ProgramFiles"), "Xray", name)} {
		if filepath.IsAbs(p) && isFile(p) {
			return p, nil
		}
	}
	return "", fail(api.ErrXrayMissing, "xray executable not found; set its path in the settings")
}

// xrayCmd prepares a command with the environment every xray call needs.
func (e *Engine) xrayCmd(ctx context.Context, bin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(bin)
	cmd.Env = os.Environ()
	if dir := e.settings().AssetDir; dir != "" {
		cmd.Env = append(cmd.Env, "XRAY_LOCATION_ASSET="+dir)
	}
	hideWindow(cmd)
	return cmd
}

func (e *Engine) xrayVersion(bin string) (string, error) {
	st, err := os.Stat(bin)
	if err != nil {
		return "", err
	}
	key := fmt.Sprint(bin, st.ModTime(), st.Size())
	e.verMu.Lock()
	defer e.verMu.Unlock()
	if e.verKey == key {
		return e.ver, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := e.xrayCmd(ctx, bin, "version").Output()
	f := strings.Fields(string(out))
	if err != nil || len(f) < 2 || f[0] != "Xray" {
		return "", fmt.Errorf("%s does not look like an xray executable", bin)
	}
	e.verKey, e.ver = key, f[1]
	return e.ver, nil
}

// testConfig lets xray validate a config without running it.
func (e *Engine) testConfig(ctx context.Context, bin string, cfg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rt, _ := xconf.Runtime(cfg, "127.0.0.1:0")
	cmd := e.xrayCmd(ctx, bin, "run", "-test", "-format", "json", "-c", "stdin:")
	cmd.Stdin = bytes.NewReader(rt)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		return fail(api.ErrXrayMissing, "cannot run xray: %v", err)
	}
	return fail(api.ErrInvalid, "%s", failureText(string(out)))
}

// failureText extracts the interesting part of xray's output.
func failureText(out string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r", "")), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if _, msg, ok := strings.Cut(lines[i], "Failed to start: "); ok {
			return msg
		}
	}
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, "\n")
}

// apiCall runs one "xray api" command against a running instance.
//
// Going through the installed binary's own gRPC client, instead of linking
// xray-core, guarantees that the messages match the server: xray's protobuf
// types and JSON schema change between releases. Payloads always go through
// stdin; as arguments, tags would be mistaken for file names or flags.
func (e *Engine) apiCall(ctx context.Context, bin, addr, command string, payload any) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if strings.HasPrefix(addr, "/") {
		addr = "unix://" + addr
	}
	cmd := e.xrayCmd(ctx, bin, "api", command, "--server="+addr, "-t", "30")
	cmd.Stdin = bytes.NewReader(xconf.JSON(payload))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s: %s", command, msg)
	}
	return nil
}

func freeAddr() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}
