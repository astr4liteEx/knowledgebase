package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func installTestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func chainkitDir(t *testing.T) string {
	t.Helper()
	for _, dir := range []string{
		os.Getenv("CHAINKIT_DIR"),
		filepath.Join("..", "..", "..", "chainkit"),
	} {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "scripts", "install.sh")); err == nil {
			abs, err := filepath.Abs(dir)
			if err != nil {
				t.Fatal(err)
			}
			return abs
		}
	}
	t.Fatal("chainkit not found; set CHAINKIT_DIR or check it out beside knowledgebase")
	return ""
}

// installTestPackage lays out the shared installer and package definition as
// an archive (or a source root invoking them directly) carries them.
func installTestPackage(t *testing.T, root string) {
	t.Helper()
	chainkit := chainkitDir(t)
	for src, dest := range map[string]string{
		filepath.Join(chainkit, "scripts", "install.sh"):     filepath.Join(root, "install.sh"),
		filepath.Join("..", "..", ".chainkit", "package.sh"): filepath.Join(root, ".chainkit", "package.sh"),
	} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		installTestFile(t, dest, string(data), 0o644)
	}
}

func runInstaller(t *testing.T, script, home, prefix, path string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	argv := append([]string{script, "--prefix", prefix}, args...)
	cmd := exec.Command("bash", argv...)
	cmd.Env = append([]string{
		"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "PATH=" + path,
	}, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func assertInstalled(t *testing.T, prefix, name string, want bool) {
	t.Helper()
	_, err := os.Stat(filepath.Join(prefix, "bin", name))
	if want && err != nil {
		t.Fatalf("%s not installed: %v", name, err)
	}
	if !want && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s unexpectedly installed: %v", name, err)
	}
}

func TestInstallerSelectsReleaseBinaries(t *testing.T) {
	for _, tc := range []struct {
		name          string
		args          []string
		client        bool
		server        bool
		keep          []string
		archiveClient bool
		archiveServer bool
		rptTUI        bool
	}{
		{name: "default", client: true, server: true, archiveClient: true, archiveServer: true},
		{name: "client-only", args: []string{"--client-only"}, client: true, keep: []string{"knowledgebase-server"}, archiveClient: true},
		{name: "server-only", args: []string{"--server-only"}, server: true, keep: []string{"knowledgebase", "knowledgebase-stats"}, archiveServer: true},
		{name: "client-with-tui", args: []string{"--client-only", "--report-tui"}, client: true, archiveClient: true, rptTUI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive, home := t.TempDir(), t.TempDir()
			script := filepath.Join(archive, "install.sh")
			installTestPackage(t, archive)
			if tc.archiveClient {
				installTestFile(t, filepath.Join(archive, "bin", "knowledgebase"), "#!/bin/sh\nprintf 'knowledgebase 1.2.3\\n'\n", 0o755)
			}
			if tc.archiveServer {
				installTestFile(t, filepath.Join(archive, "bin", "knowledgebase-server"), "#!/bin/sh\nprintf 'knowledgebase-server 1.2.3\\n'\n", 0o755)
			}
			installTestFile(t, filepath.Join(archive, "bin", "knowledgebase-stats"), "#!/bin/sh\n", 0o755)
			installTestFile(t, filepath.Join(archive, "integrations", "report-tui", "knowledgebase.yaml"), "chains: {}\n", 0o644)
			prefix := filepath.Join(home, "prefix with spaces")
			for _, name := range tc.keep {
				installTestFile(t, filepath.Join(prefix, "bin", name), "existing "+name, 0o600)
			}
			out, err := runInstaller(t, script, home, prefix, "/usr/bin:/bin", nil, tc.args...)
			if err != nil {
				t.Fatalf("install: %v\n%s", err, out)
			}
			if !strings.Contains(out, "1.2.3") {
				t.Fatalf("missing installed version: %s", out)
			}
			_, err = os.Stat(filepath.Join(home, "config", "report-tui", "chains.d", "knowledgebase.yaml"))
			if (tc.rptTUI && err != nil) || (!tc.rptTUI && !errors.Is(err, os.ErrNotExist)) {
				t.Fatalf("report-tui chains: wanted %t: %v", tc.rptTUI, err)
			}
			for _, name := range tc.keep {
				data, err := os.ReadFile(filepath.Join(prefix, "bin", name))
				if err != nil || string(data) != "existing "+name {
					t.Fatalf("unselected %s was changed: %q, %v", name, data, err)
				}
			}
			if len(tc.keep) == 0 {
				assertInstalled(t, prefix, "knowledgebase", tc.client)
				assertInstalled(t, prefix, "knowledgebase-server", tc.server)
				assertInstalled(t, prefix, "knowledgebase-stats", tc.client)
			} else if tc.client {
				assertInstalled(t, prefix, "knowledgebase", true)
				assertInstalled(t, prefix, "knowledgebase-stats", true)
			} else {
				assertInstalled(t, prefix, "knowledgebase-server", true)
			}
		})
	}
}

func TestInstallerBuildsOnlySelectedSourceBinaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		client bool
		server bool
	}{
		{name: "default", client: true, server: true},
		{name: "client-only", args: []string{"--client-only"}, client: true},
		{name: "server-only", args: []string{"--server-only"}, server: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			script := filepath.Join(root, "install.sh")
			installTestPackage(t, root)
			installTestFile(t, filepath.Join(root, "go.mod"), "module example.test/kb\n", 0o644)
			installTestFile(t, filepath.Join(root, "extensions", "knowledgebase-stats"), "#!/bin/sh\nVERSION=0.0.0-dev # stamped\n", 0o755)
			fakeBin := filepath.Join(home, "fake-bin")
			fakeGo := `#!/bin/sh
printf 'CGO_ENABLED=%s %s\n' "$CGO_ENABLED" "$*" >> "$GO_BUILD_LOG"
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-o" ]; then shift; out=$1; fi
  shift
done
printf '#!/bin/sh\nexit 0\n' > "$out"
chmod +x "$out"
`
			installTestFile(t, filepath.Join(fakeBin, "go"), fakeGo, 0o755)
			log := filepath.Join(home, "go-build.log")
			prefix := filepath.Join(home, "prefix")
			out, err := runInstaller(t, script, home, prefix, fakeBin+":/usr/bin:/bin", []string{"GO_BUILD_LOG=" + log}, tc.args...)
			if err != nil {
				t.Fatalf("source install: %v\n%s", err, out)
			}
			assertInstalled(t, prefix, "knowledgebase", tc.client)
			assertInstalled(t, prefix, "knowledgebase-server", tc.server)
			assertInstalled(t, prefix, "knowledgebase-stats", tc.client)
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			targets := map[string]bool{}
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if !strings.HasPrefix(line, "CGO_ENABLED=0 ") {
					t.Fatalf("build was not static: %s", line)
				}
				fields := strings.Fields(line)
				targets[fields[len(fields)-1]] = true
			}
			if targets["./cmd/knowledgebase"] != tc.client || targets["./cmd/knowledgebase-server"] != tc.server ||
				len(targets) != boolCount(tc.client)+boolCount(tc.server) {
				t.Fatalf("unexpected builds: %s", data)
			}
		})
	}
}

func boolCount(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestInstallerRejectsConflictingSelectionsBeforeWriting(t *testing.T) {
	archive, home := t.TempDir(), t.TempDir()
	script := filepath.Join(archive, "install.sh")
	installTestPackage(t, archive)
	for _, args := range [][]string{
		{"--client-only", "--server-only"},
		{"--server-only", "--client-only"},
		{"--server-only", "--report-tui"},
		{"--report-tui", "--server-only"},
	} {
		prefix := filepath.Join(home, "not-created")
		out, err := runInstaller(t, script, home, prefix, "/usr/bin:/bin", nil, args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != ExitUsage {
			t.Fatalf("%v: want exit 2, got %v: %s", args, err, out)
		}
		if _, err := os.Stat(prefix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%v created the prefix: %v", args, err)
		}
	}
}

func TestInstallerRejectsMissingRequestedArchiveBinary(t *testing.T) {
	archive, home := t.TempDir(), t.TempDir()
	script := filepath.Join(archive, "install.sh")
	installTestPackage(t, archive)
	installTestFile(t, filepath.Join(archive, "bin", "knowledgebase"), "#!/bin/sh\n", 0o755)
	prefix := filepath.Join(home, "prefix")
	out, err := runInstaller(t, script, home, prefix, "/usr/bin:/bin", nil)
	if err == nil || !strings.Contains(out, "missing executable bin/knowledgebase-server") {
		t.Fatalf("missing server: %v: %s", err, out)
	}
	assertInstalled(t, prefix, "knowledgebase", false)
}
