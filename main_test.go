package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func TestRunWorkingTreeIncludesTrackedAndUntracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := t.TempDir()
	var err error
	gitTestCommand(t, repo, "init", "-q")
	gitTestCommand(t, repo, "config", "user.email", "chunk@example.test")
	gitTestCommand(t, repo, "config", "user.name", "Chunk Test")
	if err = os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitTestCommand(t, repo, "add", "tracked.txt")
	gitTestCommand(t, repo, "commit", "-qm", "initial")
	if err = os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, "added.txt"), []byte("added\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, "README.md"), []byte("root readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch, err := gitDiff(repo, false, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"tracked.txt", "-old", "+new", "added.txt", "+added", "README.md", "+root readme"} {
		if !strings.Contains(string(patch), expected) {
			t.Errorf("patch missing %q: %s", expected, patch)
		}
	}
}

func TestFindRepository(t *testing.T) {
	repo := t.TempDir()
	gitTestCommand(t, repo, "init", "-q")
	nested := filepath.Join(repo, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := findRepository(nested)
	if err != nil {
		t.Fatal(err)
	}
	if root != repo {
		t.Fatalf("root = %q, want %q", root, repo)
	}
}

func gitTestCommand(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}
