package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// serviceTest: a temp HOME and working directory, a config naming two
// credential variables (one set), a fake binary and recorded commands.
func serviceTest(t *testing.T) (home, config string, cmds *[]string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	work := t.TempDir()
	t.Chdir(work)
	t.Setenv("FUNDA_DB", "")
	t.Setenv("TEST_TG_TOKEN", "secret-token")
	t.Setenv("TEST_TG_CHAT", "")
	config = filepath.Join(work, "monitor.yaml")
	if err := os.WriteFile(config, []byte("providers:\n  tg: {type: telegram, token_env: TEST_TG_TOKEN, chat_id_env: TEST_TG_CHAT}\nwatches: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreExe, restoreCmd := serviceExecutable, serviceCmd
	serviceExecutable = func() (string, error) { return "/opt/funda bin/funda", nil }
	cmds = &[]string{}
	serviceCmd = func(name string, args ...string) ([]byte, error) {
		*cmds = append(*cmds, name+" "+strings.Join(args, " "))
		return []byte("state = running\npid = 42\n"), nil
	}
	t.Cleanup(func() { serviceExecutable, serviceCmd = restoreExe, restoreCmd })
	return home, config, cmds
}

func TestServiceSpecMonitor(t *testing.T) {
	home, config, _ := serviceTest(t)
	spec, err := buildServiceSpec("io.github.sc0vu.funda", false, "monitor.yaml", "127.0.0.1:8787", "", "", home)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/opt/funda bin/funda", "serve", "--watch", "--config", config, "--addr", "127.0.0.1:8787"}
	if strings.Join(spec.Args, "|") != strings.Join(want, "|") {
		t.Errorf("args %q", spec.Args)
	}
	cwd, _ := os.Getwd()
	if spec.Env["FUNDA_DB"] != filepath.Join(cwd, "funda.db") || spec.Env["TEST_TG_TOKEN"] != "secret-token" {
		t.Errorf("env %v", spec.Env)
	}
	if len(spec.Missing) != 1 || spec.Missing[0] != "TEST_TG_CHAT" {
		t.Errorf("missing %v", spec.Missing)
	}
}

func TestServiceSpecAgentWithoutConfig(t *testing.T) {
	home, _, _ := serviceTest(t)
	t.Setenv("FUNDA_AGENT_TOKEN", "tok")
	spec, err := buildServiceSpec("io.github.sc0vu.funda-agent", true, "nope.yaml", "", "http://mac:8787", "FUNDA_AGENT_TOKEN", home)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(spec.Args, " ") != "/opt/funda bin/funda agent --server http://mac:8787 --token-env FUNDA_AGENT_TOKEN" || spec.Env["FUNDA_AGENT_TOKEN"] != "tok" {
		t.Errorf("spec %+v", spec)
	}
}

func TestServiceInstallDarwin(t *testing.T) {
	home, _, cmds := serviceTest(t)
	spec, err := buildServiceSpec("io.github.sc0vu.funda", false, "monitor.yaml", "127.0.0.1:8787", "", "", home)
	if err != nil {
		t.Fatal(err)
	}
	if err := captureStdoutErr(t, func() error { return installService(context.Background(), "darwin", home, spec, false) }); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(home, "Library", "LaunchAgents", "io.github.sc0vu.funda.plist")
	b, err := os.ReadFile(def)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(def); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	for _, want := range []string{"<string>/opt/funda bin/funda</string>", "<string>--watch</string>", "<key>TEST_TG_TOKEN</key><string>secret-token</string>", "<key>KeepAlive</key><true/>"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("plist lacks %s:\n%s", want, b)
		}
	}
	if len(*cmds) != 2 || !strings.HasPrefix((*cmds)[0], "launchctl bootout gui/") || !strings.HasPrefix((*cmds)[1], "launchctl bootstrap gui/") {
		t.Errorf("commands %q", *cmds)
	}
	// --print hides secrets and changes nothing.
	*cmds = nil
	out := string(captureStdout(t, func() error { return installService(context.Background(), "darwin", home, spec, true) }))
	if strings.Contains(out, "secret-token") || !strings.Contains(out, "<key>TEST_TG_TOKEN</key><string>&lt;set&gt;</string>") || len(*cmds) != 0 {
		t.Errorf("print leaked or ran: %v\n%s", *cmds, out)
	}
	if err := captureStdoutErr(t, func() error { return uninstallService("darwin", home, "io.github.sc0vu.funda") }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(def); !os.IsNotExist(err) {
		t.Error("plist left after uninstall")
	}
}

func TestServiceInstallLinux(t *testing.T) {
	home, _, cmds := serviceTest(t)
	spec, err := buildServiceSpec("io.github.sc0vu.funda", false, "monitor.yaml", "127.0.0.1:8787", "", "", home)
	if err != nil {
		t.Fatal(err)
	}
	if err := captureStdoutErr(t, func() error { return installService(context.Background(), "linux", home, spec, false) }); err != nil {
		t.Fatal(err)
	}
	unit, _ := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "funda.service"))
	env, _ := os.ReadFile(filepath.Join(home, ".config", "funda-cli", "funda.env"))
	if !strings.Contains(string(unit), `ExecStart="/opt/funda bin/funda" "serve" "--watch"`) || strings.Contains(string(unit), "secret-token") {
		t.Errorf("unit:\n%s", unit)
	}
	if !strings.Contains(string(env), `TEST_TG_TOKEN="secret-token"`) {
		t.Errorf("env file:\n%s", env)
	}
	if fi, _ := os.Stat(filepath.Join(home, ".config", "funda-cli", "funda.env")); fi.Mode().Perm() != 0o600 {
		t.Errorf("env mode %v", fi.Mode().Perm())
	}
	if strings.Join(*cmds, ";") != "systemctl --user daemon-reload;systemctl --user enable --now funda.service;systemctl --user restart funda.service" {
		t.Errorf("commands %q", *cmds)
	}
}

func TestServiceStatusDarwin(t *testing.T) {
	home, _, _ := serviceTest(t)
	out := string(captureStdout(t, func() error { return serviceStatus("darwin", home, "io.github.sc0vu.funda") }))
	if !strings.Contains(out, "not installed") {
		t.Errorf("status: %q", out)
	}
	def := filepath.Join(home, "Library", "LaunchAgents", "io.github.sc0vu.funda.plist")
	_ = os.MkdirAll(filepath.Dir(def), 0o700)
	_ = os.WriteFile(def, []byte("x"), 0o600)
	out = string(captureStdout(t, func() error { return serviceStatus("darwin", home, "io.github.sc0vu.funda") }))
	if !strings.Contains(out, "running (pid 42)") {
		t.Errorf("status: %q", out)
	}
}

func TestSystemdQuote(t *testing.T) {
	if got := systemdQuote(`a "b" 100% $HOME\x`); got != `"a \"b\" 100%% $$HOME\\x"` {
		t.Errorf("got %s", got)
	}
}

func TestServiceUnsupportedOS(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Skip("supported here")
	}
	if err := runService(context.Background(), []string{"status"}); err == nil {
		t.Error("no error on an unsupported OS")
	}
}
