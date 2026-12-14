package app

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/sc0vu/funda-cli/internal/logging"
	"github.com/sc0vu/funda-cli/internal/monitor"
)

// funda service installs the monitor (funda serve --watch) or an agent
// (funda agent) as a background service of the logged-in user: a launchd
// LaunchAgent on macOS, a systemd user unit on Linux. A user service, not
// a system one: automatic applications need Chrome and the user's
// desktop session.
//
// Services do not get the shell's environment, so install copies the
// variables the config names (provider credentials, the agent token) and
// FUNDA_DB into the service definition, readable by the user only.

// serviceCmd runs launchctl/systemctl; tests replace it.
var serviceCmd = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// serviceExecutable is the binary the service runs; tests replace it.
var serviceExecutable = os.Executable

// serviceSpec is one service to install.
type serviceSpec struct {
	Label   string            // io.github.sc0vu.funda or ...funda-agent
	Args    []string          // absolute binary first
	Env     map[string]string // values to set; secrets included
	Missing []string          // variable names the config needs but are unset
	WorkDir string
	LogFile string // macOS
}

func runService(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(serviceUsage)
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("service "+sub, flag.ContinueOnError)
	agent := fs.Bool("agent", false, "the agent service (funda agent) instead of the monitor (funda serve --watch)")
	path := fs.String("config", monitor.DefaultPath(), "monitor config; for --agent, the config with the apply section (optional)")
	addr := fs.String("addr", defaultServeAddr, "address funda serve listens on")
	server := fs.String("server", "http://127.0.0.1:8787", "with --agent: the funda serve URL")
	tokenEnv := fs.String("token-env", "FUNDA_AGENT_TOKEN", "with --agent: variable holding the agent token")
	printOnly := fs.Bool("print", false, "print what install would write and run, with secrets hidden; change nothing")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	goos := runtime.GOOS
	if goos != "darwin" && goos != "linux" {
		return fmt.Errorf("service: not supported on %s; run funda serve --watch from Task Scheduler (at log on) instead", goos)
	}
	label := "io.github.sc0vu.funda"
	if *agent {
		label += "-agent"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	switch sub {
	case "install":
		spec, err := buildServiceSpec(label, *agent, *path, *addr, *server, *tokenEnv, home)
		if err != nil {
			return err
		}
		return installService(ctx, goos, home, spec, *printOnly)
	case "uninstall":
		return uninstallService(goos, home, label)
	case "status":
		return serviceStatus(goos, home, label)
	}
	return fmt.Errorf("service: unknown command %q (install, uninstall, status)", sub)
}

const serviceUsage = `Usage:
  funda service install [--config FILE] [--addr ADDR] [--print]
      run "funda serve --watch" in the background, at login and after crashes
  funda service install --agent [--server URL] [--token-env NAME] [--config FILE] [--print]
      run "funda agent" in the background instead
  funda service status [--agent]
  funda service uninstall [--agent]

macOS: a LaunchAgent in ~/Library/LaunchAgents, logs in ~/Library/Logs.
Linux: a systemd user unit (systemctl --user, journalctl --user -u funda).
The variables the config names (credentials, agent token) and FUNDA_DB are
copied from this shell into the service, readable by you only: set them
before installing, and reinstall after changing them.
`

// buildServiceSpec works out the command, environment and paths.
func buildServiceSpec(label string, agent bool, config, addr, server, tokenEnv, home string) (serviceSpec, error) {
	exe, err := serviceExecutable()
	if err != nil {
		return serviceSpec{}, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if strings.Contains(exe, string(filepath.Separator)+"go-build") {
		return serviceSpec{}, errors.New("service: run an installed funda binary, not go run")
	}
	db := os.Getenv("FUNDA_DB")
	if db == "" {
		db = "funda.db"
	}
	if db, err = filepath.Abs(db); err != nil {
		return serviceSpec{}, err
	}
	spec := serviceSpec{Label: label, Env: map[string]string{"FUNDA_DB": db}, WorkDir: filepath.Dir(db)}
	var names []string
	var cfg *monitor.Config
	if config != "" {
		if _, statErr := os.Stat(config); statErr == nil || !agent {
			c, err := monitor.Load(config)
			if err != nil {
				return serviceSpec{}, err
			}
			cfg = &c
			if config, err = filepath.Abs(config); err != nil {
				return serviceSpec{}, err
			}
		} else {
			config = ""
		}
	}
	if agent {
		spec.Args = []string{exe, "agent", "--server", server, "--token-env", tokenEnv}
		if config != "" {
			spec.Args = append(spec.Args, "--config", config)
		}
		names = append(names, tokenEnv)
		spec.LogFile = filepath.Join(home, "Library", "Logs", "funda-agent.log")
	} else {
		if cfg == nil {
			return serviceSpec{}, errors.New("service: --config is required for the monitor")
		}
		spec.Args = []string{exe, "serve", "--watch", "--config", config, "--addr", addr}
		for _, p := range cfg.Providers {
			names = append(names, p.TokenEnv, p.ChatIDEnv, p.URLEnv, p.UsernameEnv, p.PasswordEnv)
		}
		if cfg.Agent != nil {
			names = append(names, cfg.Agent.TokenEnv)
		}
		spec.LogFile = filepath.Join(home, "Library", "Logs", "funda.log")
	}
	for _, n := range append(names, "FUNDA_BROWSER_PROFILE", "FUNDA_CHROME", "PATH") {
		if n == "" || spec.Env[n] != "" {
			continue
		}
		if v, ok := os.LookupEnv(n); ok && v != "" {
			spec.Env[n] = v
		} else if n != "FUNDA_BROWSER_PROFILE" && n != "FUNDA_CHROME" && n != "PATH" {
			spec.Missing = append(spec.Missing, n)
		}
	}
	sort.Strings(spec.Missing)
	return spec, nil
}

// servicePaths returns the definition file and, on Linux, the env file.
func servicePaths(goos, home, label string) (def, env string) {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), ""
	}
	name := strings.TrimPrefix(label, "io.github.sc0vu.")
	return filepath.Join(home, ".config", "systemd", "user", name+".service"),
		filepath.Join(home, ".config", "funda-cli", name+".env")
}

func installService(ctx context.Context, goos, home string, spec serviceSpec, printOnly bool) error {
	log := logging.From(ctx)
	for _, n := range spec.Missing {
		log.Warn("service: variable named in the config is not set in this shell; the service will run without it", "variable", n)
	}
	def, envPath := servicePaths(goos, home, spec.Label)
	var files [][2]string // path, content
	var cmds [][]string
	uid := strconv.Itoa(os.Getuid())
	if goos == "darwin" {
		files = append(files, [2]string{def, launchdPlist(spec, false)})
		cmds = [][]string{{"launchctl", "bootout", "gui/" + uid + "/" + spec.Label}, {"launchctl", "bootstrap", "gui/" + uid, def}}
	} else {
		files = append(files, [2]string{envPath, systemdEnv(spec, false)}, [2]string{def, systemdUnit(spec, envPath)})
		name := filepath.Base(def)
		cmds = [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", name}, {"systemctl", "--user", "restart", name}}
	}
	if printOnly {
		for _, f := range files {
			content := f[1]
			if goos == "darwin" {
				content = launchdPlist(spec, true)
			} else if f[0] == envPath {
				content = systemdEnv(spec, true)
			}
			fmt.Printf("# %s\n%s\n", f[0], content)
		}
		for _, c := range cmds {
			fmt.Println("$ " + strings.Join(c, " "))
		}
		return nil
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f[0]), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(f[0], []byte(f[1]), 0o600); err != nil {
			return err
		}
		if err := os.Chmod(f[0], 0o600); err != nil { // an earlier, wider file
			return err
		}
	}
	if spec.LogFile != "" && goos == "darwin" {
		_ = os.MkdirAll(filepath.Dir(spec.LogFile), 0o755)
	}
	for i, c := range cmds {
		out, err := serviceCmd(c[0], c[1:]...)
		if err != nil && !(goos == "darwin" && i == 0) { // bootout fails when not loaded
			return fmt.Errorf("service: %s: %v: %s", strings.Join(c, " "), err, strings.TrimSpace(string(out)))
		}
	}
	fmt.Printf("Installed %s (%s).\n", spec.Label, def)
	if goos == "darwin" {
		fmt.Printf("Logs: %s\n", spec.LogFile)
	} else {
		fmt.Printf("Logs: journalctl --user -u %s\n", filepath.Base(def))
	}
	return nil
}

func uninstallService(goos, home, label string) error {
	def, envPath := servicePaths(goos, home, label)
	if goos == "darwin" {
		_, _ = serviceCmd("launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+label)
	} else {
		_, _ = serviceCmd("systemctl", "--user", "disable", "--now", filepath.Base(def))
	}
	removed := false
	for _, p := range []string{def, envPath} {
		if p == "" {
			continue
		}
		if err := os.Remove(p); err == nil {
			removed = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if goos == "linux" {
		_, _ = serviceCmd("systemctl", "--user", "daemon-reload")
	}
	if !removed {
		fmt.Printf("%s was not installed.\n", label)
		return nil
	}
	fmt.Printf("Removed %s.\n", label)
	return nil
}

func serviceStatus(goos, home, label string) error {
	def, _ := servicePaths(goos, home, label)
	if _, err := os.Stat(def); err != nil {
		fmt.Printf("%s: not installed\n", label)
		return nil
	}
	var out []byte
	var err error
	if goos == "darwin" {
		out, err = serviceCmd("launchctl", "print", "gui/"+strconv.Itoa(os.Getuid())+"/"+label)
		if err != nil {
			fmt.Printf("%s: installed (%s), not loaded\n", label, def)
			return nil
		}
		state, pid := "", ""
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if v, ok := strings.CutPrefix(line, "state = "); ok && state == "" {
				state = v
			}
			if v, ok := strings.CutPrefix(line, "pid = "); ok && pid == "" {
				pid = v
			}
		}
		fmt.Printf("%s: %s", label, state)
		if pid != "" {
			fmt.Printf(" (pid %s)", pid)
		}
		fmt.Printf("\n  %s\n", def)
		return nil
	}
	out, _ = serviceCmd("systemctl", "--user", "is-active", filepath.Base(def))
	fmt.Printf("%s: %s\n  %s\n", label, strings.TrimSpace(string(out)), def)
	return nil
}

// launchdPlist renders the LaunchAgent; hide replaces values with "<set>".
func launchdPlist(spec serviceSpec, hide bool) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + esc(spec.Label) + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range spec.Args {
		b.WriteString("\t\t<string>" + esc(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	for _, k := range sortedKeys(spec.Env) {
		v := spec.Env[k]
		if hide && k != "FUNDA_DB" && k != "PATH" {
			v = "<set>"
		}
		b.WriteString("\t\t<key>" + esc(k) + "</key><string>" + esc(v) + "</string>\n")
	}
	b.WriteString(`	</dict>
	<key>WorkingDirectory</key><string>` + esc(spec.WorkDir) + `</string>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>30</integer>
	<key>StandardOutPath</key><string>` + esc(spec.LogFile) + `</string>
	<key>StandardErrorPath</key><string>` + esc(spec.LogFile) + `</string>
</dict>
</plist>
`)
	return b.String()
}

// systemdUnit renders the user unit; secrets live in the env file.
func systemdUnit(spec serviceSpec, envFile string) string {
	quoted := make([]string, len(spec.Args))
	for i, a := range spec.Args {
		quoted[i] = systemdQuote(a)
	}
	return `[Unit]
Description=funda (` + spec.Label + `)
After=network-online.target

[Service]
ExecStart=` + strings.Join(quoted, " ") + `
EnvironmentFile=` + systemdQuote(envFile) + `
WorkingDirectory=` + systemdQuote(spec.WorkDir) + `
Restart=always
RestartSec=30

[Install]
WantedBy=default.target
`
}

// systemdEnv renders the EnvironmentFile; hide replaces values.
func systemdEnv(spec serviceSpec, hide bool) string {
	var b strings.Builder
	b.WriteString("# Written by funda service install; readable by you only.\n")
	for _, k := range sortedKeys(spec.Env) {
		v := spec.Env[k]
		if hide && k != "FUNDA_DB" && k != "PATH" {
			v = "<set>"
		}
		b.WriteString(k + `="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v) + "\"\n")
	}
	return b.String()
}

// systemdQuote quotes one word for ExecStart and similar settings.
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(s) + `"`
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
