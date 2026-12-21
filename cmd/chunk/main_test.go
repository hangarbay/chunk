package main

import (
	"bytes"
	"github.com/hangarbay/chunk/internal/store"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunPatchInput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	patch := "diff --git a/a b/a\n"
	if err := run([]string{"--patch", "--static"}, strings.NewReader(patch), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != patch {
		t.Fatalf("output = %q, want %q", stdout.String(), patch)
	}
}

func TestRunHelpWithoutRepository(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Usage: chunk") {
		t.Fatalf("unexpected help output: %q", stdout.String())
	}
}

func TestRunDiffRevisionStatic(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := gitTestRepository(t)
	t.Chdir(repo)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "HEAD^", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"second.txt", "+two", "-one", "+one changed"} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("diff HEAD^ output missing %q: %s", expected, stdout.String())
		}
	}
}

func TestRunDiffTwoRevisionsWithPathspec(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := gitTestRepository(t)
	t.Chdir(repo)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "HEAD~1", "HEAD", "--static", "--", "second.txt"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	if !strings.Contains(out, "second.txt") || !strings.Contains(out, "+two") {
		t.Errorf("pathspec output missing second.txt: %s", out)
	}
	if strings.Contains(out, "first.txt") {
		t.Errorf("pathspec leaked first.txt: %s", out)
	}
}

func TestRunShowDefaultsToHeadStatic(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := gitTestRepository(t)
	t.Chdir(repo)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"show", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	if !strings.Contains(out, "second commit") || !strings.Contains(out, "+two") {
		t.Errorf("show did not render the HEAD commit: %s", out)
	}
	if strings.Contains(out, "first commit") {
		t.Errorf("show leaked an older commit: %s", out)
	}
}

func TestRunReviewCommandsRejectInvalidArguments(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := gitTestRepository(t)
	t.Chdir(repo)
	cases := map[string][]string{
		"diff with three revisions": {"diff", "HEAD", "HEAD^", "HEAD~2", "--static"},
		"diff staged with revision": {"diff", "--staged", "HEAD^", "--static"},
		"show with staged":          {"show", "--staged", "--static"},
		"unknown option":            {"diff", "--bogus", "--static"},
		"invalid revision":          {"diff", "definitely-not-a-ref", "--static"},
	}
	for name, args := range cases {
		var stdout, stderr bytes.Buffer
		if err := run(args, strings.NewReader(""), &stdout, &stderr); err == nil {
			t.Errorf("%s: expected a non-zero style error", name)
		}
	}
}

func TestRunDiffOutsideRepositoryWithoutReposSucceedsEmpty(t *testing.T) {
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty output outside any repository, got %q", stdout.String())
	}
}

func TestRunRevisionCommandsStillRequireRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"show", "--static"}, {"diff", "HEAD", "--static"}} {
		var stdout, stderr bytes.Buffer
		if err := run(args, strings.NewReader(""), &stdout, &stderr); err == nil {
			t.Fatalf("%v should fail outside a repository", args)
		}
	}
}

func TestRunNestedFlagAggregatesNestedRepositories(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	parent := t.TempDir()
	initGitRepository(t, parent, "a.txt", "a\n")
	if err := os.WriteFile(filepath.Join(parent, "a.txt"), []byte("a\ndirty parent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"child1", "child2"} {
		dir := filepath.Join(parent, name)
		initGitRepository(t, dir, "b.txt", "b\n")
		if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\ndirty "+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake := filepath.Join(parent, "node_modules", "fake")
	initGitRepository(t, fake, "f.txt", "f\n")
	if err := os.WriteFile(filepath.Join(fake, "f.txt"), []byte("f\ndirty fake\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout.String(), "child1") || strings.Contains(stdout.String(), "# Repository:") {
		t.Fatalf("default invocation must not include nested repositories: %s", stdout.String())
	}
	stdout.Reset()
	if err := run([]string{"--static", "--nested"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	for _, expected := range []string{"dirty parent", "# Repository: child1", "# Repository: child2", "dirty child1", "dirty child2"} {
		if !strings.Contains(out, expected) {
			t.Errorf("nested output missing %q", expected)
		}
	}
	if !strings.Contains(out, "# Repository: "+filepath.Base(parent)) {
		t.Errorf("nested output missing the containing repository header")
	}
	if strings.Index(out, "dirty parent") > strings.Index(out, "dirty child1") {
		t.Fatal("containing repository must aggregate first")
	}
	if strings.Contains(out, "node_modules") || strings.Contains(out, "dirty fake") {
		t.Errorf("nested output leaked a skipped directory: %s", out)
	}
}

func TestRunDiffSubcommandAggregatesOutsideRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	work := t.TempDir()
	for _, pair := range [][2]string{{"svc-a", "a"}, {"svc-b", "b"}} {
		dir := filepath.Join(work, pair[0])
		initGitRepository(t, dir, "main.go", "package "+pair[1]+"\n")
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package "+pair[1]+"\n// dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(work)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	for _, expected := range []string{"# Repository: svc-a", "# Repository: svc-b"} {
		if !strings.Contains(out, expected) {
			t.Errorf("diff subcommand outside a repository missing %q: %s", expected, out)
		}
	}
}

func TestRunDiffWithRevisionStaysSingleRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	parent := t.TempDir()
	initGitRepository(t, parent, "a.txt", "a\n")
	if err := os.WriteFile(filepath.Join(parent, "a.txt"), []byte("a\ndirty parent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(parent, "child1")
	initGitRepository(t, child, "b.txt", "b\n")
	if err := os.WriteFile(filepath.Join(child, "b.txt"), []byte("b\ndirty child\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(parent)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "HEAD", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	if !strings.Contains(out, "dirty parent") {
		t.Errorf("revision diff missing parent changes: %s", out)
	}
	if strings.Contains(out, "dirty child") || strings.Contains(out, "# Repository:") {
		t.Errorf("revision diff must stay scoped to one repository: %s", out)
	}
}

func TestRunDiffRevisionAggregatesChildRepositories(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	work := t.TempDir()
	for _, pair := range [][2]string{{"svc-a", "a"}, {"svc-b", "b"}} {
		dir := filepath.Join(work, pair[0])
		initGitRepository(t, dir, "main.go", "package base\n")
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package "+pair[1]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitTestCommand(t, dir, "add", "main.go")
		gitTestCommand(t, dir, "commit", "-qm", "change")
	}
	t.Chdir(work)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"diff", "HEAD^", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	out := stdout.String()
	for _, expected := range []string{"# Repository: svc-a", "# Repository: svc-b", "-package base", "+package a", "+package b"} {
		if !strings.Contains(out, expected) {
			t.Errorf("revision diff output missing %q: %s", expected, out)
		}
	}
	if strings.Index(out, "# Repository: svc-a") > strings.Index(out, "# Repository: svc-b") {
		t.Fatalf("revision diff must preserve path order: %s", out)
	}
	stdout.Reset()
	if err := run([]string{"diff", "HEAD^", "--static", "--", "main.go"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if out = stdout.String(); !strings.Contains(out, "# Repository: svc-b") || !strings.Contains(out, "+package b") {
		t.Fatalf("revision diff pathspec did not propagate: %s", out)
	}
	stdout.Reset()
	if err := run([]string{"show", "--static"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if out = stdout.String(); !strings.Contains(out, "# Repository: svc-a") || !strings.Contains(out, "# Repository: svc-b") {
		t.Fatalf("show did not aggregate child repositories: %s", out)
	}
}

func initGitRepository(t *testing.T, dir, file, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, dir, "init", "-q")
	gitTestCommand(t, dir, "config", "user.email", "chunk@example.test")
	gitTestCommand(t, dir, "config", "user.name", "Chunk Test")
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, dir, "add", file)
	gitTestCommand(t, dir, "commit", "-qm", "initial")
}

func gitTestRepository(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitTestCommand(t, repo, "init", "-q")
	gitTestCommand(t, repo, "config", "user.email", "chunk@example.test")
	gitTestCommand(t, repo, "config", "user.name", "Chunk Test")
	if err := os.WriteFile(filepath.Join(repo, "first.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, repo, "add", "first.txt")
	gitTestCommand(t, repo, "commit", "-qm", "first commit")
	if err := os.WriteFile(filepath.Join(repo, "first.txt"), []byte("one changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "second.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, repo, "add", "second.txt")
	gitTestCommand(t, repo, "commit", "-qm", "second commit")
	return repo
}

func gitTestCommand(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func TestSessionStatusReportsWaitingBridges(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	st, err := store.Open("", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := st.UpsertBridge(store.BridgeRow{ID: "b-wait", PID: 1, CWD: "/nowhere",
		Author: "claude", StartedAt: now, SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertBridge(store.BridgeRow{ID: "b-bind", PID: 2, CWD: "/here",
		Author: "agent", BoundTo: "sess-1", StartedAt: now, SeenAt: now}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var stdout, stderr bytes.Buffer
	if err := run([]string{"session", "list"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("session list: %v (%s)", err, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"mcp bridges (2 live)", "waiting", "connected to session sess-1", "/nowhere"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}
