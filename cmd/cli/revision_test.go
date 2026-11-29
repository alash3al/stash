package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The stats tool reports the running git SHA, but no deploy build can read it
// from git: the upload and the builder image have no repository. These tests
// cover the scripts that carry the SHA into the build.

func repoFile(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildSHAScript(t *testing.T) {
	script := repoFile(t, "scripts/build-sha.sh")
	tests := []struct {
		name     string
		revision string
		env      []string
		want     string
	}{
		{name: "nothing known"},
		{name: "railway repo deploy", env: []string{"RAILWAY_GIT_COMMIT_SHA=railway1"}, want: "railway1"},
		{name: "build arg beats railway", env: []string{"GIT_SHA=arg1", "RAILWAY_GIT_COMMIT_SHA=railway1"}, want: "arg1"},
		{name: "empty build arg falls through", env: []string{"GIT_SHA=", "RAILWAY_GIT_COMMIT_SHA=railway1"}, want: "railway1"},
		{name: "revision file beats a stale variable", revision: "file1\n", env: []string{"GIT_SHA=arg1"}, want: "file1"},
		{name: "empty revision file falls through", revision: "\n", env: []string{"GIT_SHA=arg1"}, want: "arg1"},
		{name: "whitespace cannot split ldflags", env: []string{"GIT_SHA= abc -X main.version=evil\n"}, want: "abc-Xmain.version=evil"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.revision != "" {
				if err := os.WriteFile(filepath.Join(dir, "REVISION"), []byte(tt.revision), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("sh", script)
			cmd.Dir = dir
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, tt.env...)
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tt.want {
				t.Fatalf("build-sha.sh = %q, want %q", out, tt.want)
			}
		})
	}
}

func TestDockerfileStampsBuildSHA(t *testing.T) {
	b, err := os.ReadFile(repoFile(t, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`ARG GIT_SHA=""`,
		`ARG RAILWAY_GIT_COMMIT_SHA=""`,
		`-X main.gitSHA=$(sh scripts/build-sha.sh)`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Dockerfile lacks %q", want)
		}
	}
}

// deployFixture is a throwaway repository with one commit, plus a fake railway
// CLI that records its calls and keeps a copy of whatever it was told to upload.
type deployFixture struct {
	repo, calls, upload, sha string
	env                      []string
}

func newDeployFixture(t *testing.T) deployFixture {
	t.Helper()
	base := t.TempDir()
	f := deployFixture{
		repo:   filepath.Join(base, "repo"),
		calls:  filepath.Join(base, "calls"),
		upload: filepath.Join(base, "upload"),
	}
	tmp := filepath.Join(base, "tmp")
	for _, dir := range []string{f.repo, tmp} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fake := filepath.Join(base, "railway")
	body := `#!/bin/sh
echo "$*" >>"$FAKE_CALLS"
case "$1" in
status) exit "${FAKE_STATUS_EXIT:-0}" ;;
up) cp -R "$2" "$FAKE_UPLOAD"; exit "${FAKE_UP_EXIT:-0}" ;;
esac
`
	if err := os.WriteFile(fake, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	f.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + base,
		"TMPDIR=" + tmp,
		"GIT_CONFIG_NOSYSTEM=1",
		"RAILWAY_BIN=" + fake,
		"FAKE_CALLS=" + f.calls,
		"FAKE_UPLOAD=" + f.upload,
	}
	f.git(t, "init", "-q")
	f.write(t, "main.txt", "committed\n")
	script, err := os.ReadFile(repoFile(t, "scripts/deploy-railway.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.repo, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write(t, "scripts/deploy-railway.sh", string(script))
	f.git(t, "add", "main.txt", "scripts")
	f.git(t, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "one")
	f.sha = strings.TrimSpace(f.git(t, "rev-parse", "HEAD"))
	return f
}

func (f deployFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = f.repo, f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (f deployFixture) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f deployFixture) deploy(t *testing.T, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{filepath.Join(f.repo, "scripts", "deploy-railway.sh")}, args...)...)
	cmd.Dir = f.repo
	cmd.Env = append(append([]string{}, f.env...), extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (f deployFixture) assertNoLeftovers(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(f.repo, "REVISION")); !os.IsNotExist(err) {
		t.Errorf("REVISION was left in the working tree (stat err = %v)", err)
	}
	left, err := os.ReadDir(filepath.Join(filepath.Dir(f.repo), "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("temporary export not removed: %v", left)
	}
}

func TestDeployRailwayUploadsCommitWithItsSHA(t *testing.T) {
	f := newDeployFixture(t)
	f.write(t, "main.txt", "uncommitted edit\n")
	f.write(t, ".env", "SECRET=never-upload\n")

	out, err := f.deploy(t, nil)
	if err != nil {
		t.Fatalf("deploy failed: %v\n%s", err, out)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(f.upload, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read("REVISION"); got != f.sha+"\n" {
		t.Errorf("uploaded REVISION = %q, want %q", got, f.sha)
	}
	if got := read("main.txt"); got != "committed\n" {
		t.Errorf("uploaded main.txt = %q, want the committed content", got)
	}
	if _, err := os.Stat(filepath.Join(f.upload, ".env")); !os.IsNotExist(err) {
		t.Error("untracked .env was uploaded")
	}
	if !strings.Contains(out, "NOT deployed") {
		t.Errorf("no warning about uncommitted changes:\n%s", out)
	}
	calls, err := os.ReadFile(f.calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--path-as-root", "--service stash", "--environment production", "--ci"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("railway calls lack %q:\n%s", want, calls)
		}
	}
	f.assertNoLeftovers(t)
}

func TestDeployRailwayIgnoresWorkingDirectory(t *testing.T) {
	f := newDeployFixture(t)
	other := newDeployFixture(t)
	other.write(t, "other.txt", "another project\n")
	other.git(t, "add", "other.txt")
	other.git(t, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "two")

	cmd := exec.Command("sh", filepath.Join(f.repo, "scripts", "deploy-railway.sh"))
	cmd.Dir, cmd.Env = other.repo, f.env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deploy failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(f.upload, "REVISION"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != f.sha+"\n" {
		t.Errorf("uploaded REVISION = %q, want the script's own repo at %q", got, f.sha)
	}
	if _, err := os.Stat(filepath.Join(f.upload, "other.txt")); !os.IsNotExist(err) {
		t.Error("the caller's repository was uploaded")
	}
}

func TestDeployRailwayUnhappyPaths(t *testing.T) {
	tests := []struct {
		name   string
		env    []string
		args   []string
		wantUp bool
	}{
		{name: "unlinked directory", env: []string{"FAKE_STATUS_EXIT=1"}},
		{name: "unknown ref", args: []string{"no-such-ref"}},
		{name: "upload fails", env: []string{"FAKE_UP_EXIT=7"}, wantUp: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newDeployFixture(t)
			out, err := f.deploy(t, tt.env, tt.args...)
			if err == nil {
				t.Fatalf("deploy succeeded, want failure:\n%s", out)
			}
			calls, _ := os.ReadFile(f.calls)
			if gotUp := strings.Contains(string(calls), "up "); gotUp != tt.wantUp {
				t.Errorf("railway up called = %v, want %v:\n%s", gotUp, tt.wantUp, calls)
			}
			f.assertNoLeftovers(t)
		})
	}
}
