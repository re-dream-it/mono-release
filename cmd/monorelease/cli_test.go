package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("CI_COMMIT_BRANCH", "")
	t.Setenv("MONO_RELEASE_TRACE", "")
	t.Setenv("SEMVER_TRACE", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	d := t.TempDir()
	gitCmd(t, d, "init", "-q", "-b", "main")
	gitCmd(t, d, "config", "user.name", "Test")
	gitCmd(t, d, "config", "user.email", "test@example.org")
	gitCmd(t, d, "commit", "-qm", "chore: init", "--allow-empty")
	return d
}

func put(t *testing.T, dir, file, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestRepositoryConfig(t *testing.T) {
	caller, target := newRepo(t), newRepo(t)
	t.Chdir(caller)
	put(t, caller, "mono-release.yaml", "components: {caller: {paths: [app]}}")
	check := func(flag, want string) {
		t.Helper()
		cfg, _, _, err := setup("plan", options{dir: target, cfgPath: flag})
		if want == "" {
			if !os.IsNotExist(err) {
				t.Fatalf("expected missing config, got %v", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cfg.Components[want]; !ok {
			t.Fatalf("got %v, want %s", cfg.Names(), want)
		}
	}
	check("", "")
	put(t, target, "semver.yaml", "components: {legacy: {paths: [app]}}")
	check("", "legacy")
	put(t, target, "mono-release.yaml", "components: {target: {paths: [app]}}")
	check("", "target")
	check("mono-release.yaml", "caller")
	check(filepath.Join(target, "semver.yaml"), "legacy")
}

// Exercise the real flag parser and exit codes. Keep these tests serial because
// the CLI writes to process-wide stdout and stderr.
func invoke(t *testing.T, dir string, code int, args ...string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = stdout, stderr; f.Close() }()
	os.Stdout, os.Stderr = f, f
	argv := append([]string{"monorelease"}, args...)
	if dir != "" {
		argv = append(argv, "-C", dir)
	}
	got := execute(argv)
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if got != code {
		t.Fatalf("%v: exit %d, want %d: %s", argv, got, code, data)
	}
	return strings.TrimSpace(string(data))
}

func TestCLIWorkflow(t *testing.T) {
	d := newRepo(t)
	put(t, d, "mono-release.yaml", `components:
  app: {paths: [app], depends_on: [lib]}
  lib: {paths: [lib]}
umbrellas:
  suite: {all: true}
notes:
  - {for: app, file: out/app.md}
`)
	put(t, d, "app", "1")
	put(t, d, "lib", "1")
	gitCmd(t, d, "add", "-A")
	gitCmd(t, d, "commit", "-qm", "feat: first")
	check := func(want string, args ...string) {
		t.Helper()
		out := invoke(t, d, 0, args...)
		if !strings.Contains(out, want) {
			t.Fatalf("%v: expected %q in %q", args, want, out)
		}
	}
	check("app\nlib\nsuite", "__names")
	check("suite@1.0.0", "plan", "--json")
	check("app@1.0.0", "explain", "app", "--json")
	check("suite", "explain", "suite")
	check("app\nlib", "changed")
	if got := gitCmd(t, d, "tag"); got != "" {
		t.Fatalf("read commands created tags: %s", got)
	}
	check("tagged suite@1.0.0", "release")
	if got := gitCmd(t, d, "tag"); got != "app@1.0.0\nlib@1.0.0\nsuite@1.0.0" {
		t.Fatal(got)
	}
	data, err := os.ReadFile(filepath.Join(d, "out", "app.md"))
	if err != nil || !strings.Contains(string(data), "first") {
		t.Fatalf("notes: %s %v", data, err)
	}
	check("nothing to release", "release")
	check("1.0.0", "version", "app", "--stable")
	check("suite", "version")
	check("components", "version", "--json")
	check("app@1.0.0\nlib@1.0.0", "manifest", "suite")
	check("1.0.0", "manifest", "suite", "suite@1.0.0", "--component", "app")
	check("members", "manifest", "suite", "--json")
	check("first", "notes", "app", "app@1.0.0")
	check("changelog", "notes", "app", "--all")
	check("wrote out/app.md", "notes", "app", "--write")
	check("app@2.0.0", "plan", "--force", "app=major", "--json")
	put(t, d, "lib", "2")
	gitCmd(t, d, "commit", "-qam", "fix: library")
	check("app\nlib", "changed", "--base", "HEAD~1", "--with-dependents")
	check("cascade from lib", "plan")
	check("lib", "explain", "app")
	remote := t.TempDir()
	gitCmd(t, remote, "init", "--bare", "-q")
	gitCmd(t, d, "remote", "add", "origin", remote)
	check("pushed 3 tags", "release", "--push", "--no-releases", "--no-notes")
	if got := gitCmd(t, remote, "tag"); got != "app@1.0.1\nlib@1.0.1\nsuite@1.0.1" {
		t.Fatal(got)
	}
}

func TestCLIRejectsErrors(t *testing.T) {
	d := newRepo(t)
	put(t, d, "mono-release.yaml", "components: {app: {paths: [app]}}")
	for _, tc := range []struct{ args, want string }{
		{"release --ref main", "--ref"},
		{"plan --force app=huge", "bump"},
		{"plan --force =major", "empty component"},
		{"release --force app --push --remote missing", "local tags were removed"},
		{"version unknown", "unknown"},
		{"version app", "no releases"},
		{"explain unknown", "unknown"},
		{"manifest unknown", "unknown"},
		{"notes --write", "no notes"},
		{"completion other", "unknown shell"},
	} {
		out := invoke(t, d, 1, strings.Fields(tc.args)...)
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s: %s", tc.args, out)
		}
	}
	if got := gitCmd(t, d, "tag"); got != "" {
		t.Fatalf("tags after failure: %s", got)
	}
	invoke(t, "", 2, "plan", "--invalid")
	invoke(t, "", 0, "--version")
	for _, shell := range []string{"bash", "fish", "zsh"} {
		if !strings.Contains(invoke(t, "", 0, "completion", shell), "validate") {
			t.Errorf("missing validate in %s", shell)
		}
	}
}

func TestValidateWithoutGit(t *testing.T) {
	d := t.TempDir()
	put(t, d, "mono-release.yaml", "components: {app: {paths: [app]}}")
	invoke(t, d, 0, "validate")
	put(t, d, "mono-release.yaml", "initial_version: invalid\ncomponents: {app: {paths: [app]}}")
	if !strings.Contains(invoke(t, d, 1, "validate"), "initial_version") {
		t.Fatal("expected invalid version")
	}
}

func TestLibraryPerConsumer(t *testing.T) {
	d := newRepo(t)
	put(t, d, "mono-release.yaml", `libraries:
  common: {paths: [common]}
components:
  a: {paths: [a], depends_on: [common]}
  b: {paths: [b], depends_on: [common]}
umbrellas: {suite: {all: true}}
`)
	gitCmd(t, d, "tag", "b@1.0.0")
	put(t, d, "common", "new")
	gitCmd(t, d, "add", "-A")
	gitCmd(t, d, "commit", "-qm", "feat: shared logic")
	gitCmd(t, d, "tag", "a@1.0.1")
	if got := invoke(t, d, 0, "changed"); got != "b" {
		t.Fatal(got)
	}
	if got := invoke(t, d, 0, "explain", "b"); !strings.Contains(got, "cascade: common changed") {
		t.Fatal(got)
	}
	invoke(t, d, 0, "release")
	if got := gitCmd(t, d, "tag"); got != "a@1.0.1\nb@1.0.0\nb@1.0.1\nsuite@1.0.0" {
		t.Fatal(got)
	}
	if got := invoke(t, d, 0, "manifest", "suite"); got != "a@1.0.1\nb@1.0.1" {
		t.Fatal(got)
	}
	if got := invoke(t, d, 0, "notes", "b"); !strings.Contains(got, "shared logic") {
		t.Fatal(got)
	}
	if got := invoke(t, d, 0, "plan"); got != "nothing to release" {
		t.Fatal(got)
	}
	invoke(t, d, 1, "version", "common")
	invoke(t, d, 1, "plan", "--force", "common")
}

func TestLibraryPrereleaseRef(t *testing.T) {
	d := newRepo(t)
	put(t, d, "mono-release.yaml", `branches: [{name: main}, {name: beta, prerelease: beta}]
libraries: {lib: {paths: [lib]}}
components: {app: {paths: [app], depends_on: [lib]}}
`)
	gitCmd(t, d, "add", "mono-release.yaml")
	gitCmd(t, d, "commit", "-qm", "chore: configure branches")
	gitCmd(t, d, "branch", "beta")
	gitCmd(t, d, "commit", "-qm", "chore: stable", "--allow-empty")
	gitCmd(t, d, "tag", "app@1.0.0")
	gitCmd(t, d, "switch", "-q", "beta")
	put(t, d, "lib", "new")
	gitCmd(t, d, "add", "-A")
	gitCmd(t, d, "commit", "-qm", "fix: library")
	gitCmd(t, d, "switch", "-q", "main")
	if got := invoke(t, d, 0, "plan", "--ref", "beta"); !strings.Contains(got, "1.0.1-beta.1") {
		t.Fatal(got)
	}
	gitCmd(t, d, "switch", "-q", "beta")
	invoke(t, d, 0, "release")
	if got := invoke(t, d, 0, "plan"); got != "nothing to release" {
		t.Fatal(got)
	}
}
