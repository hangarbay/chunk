package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("chunk", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print version")
	showHelp := flags.Bool("help", false, "print help")
	patchInput := flags.Bool("patch", false, "read a unified patch from standard input")
	noDiff := flags.Bool("no-diff", false, "open the terminal interface without rendering the diff")
	staticOutput := flags.Bool("static", false, "print the diff without starting the terminal interface")
	paths := flags.String("paths", "", "comma-separated pathspecs")
	staged := flags.Bool("staged", false, "show staged changes")
	unstaged := flags.Bool("unstaged", false, "show unstaged changes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		_, err := fmt.Fprintln(stdout, version)
		return err
	}
	if *showHelp {
		_, err := fmt.Fprintln(stdout, "Usage: chunk [--static] [--no-diff] [--staged|--unstaged] [--paths path,...] [--patch]\nWithout options, open the colored TUI. --static prints the Git working-tree diff; --patch reads a unified patch from stdin.")
		return err
	}
	if *staticOutput && *noDiff {
		return errors.New("--static cannot be combined with --no-diff")
	}
	if *patchInput {
		if flags.NArg() != 0 || *staged || *unstaged || *paths != "" {
			return errors.New("--patch cannot be combined with repository options")
		}
		if *staticOutput {
			_, err := io.Copy(stdout, stdin)
			return err
		}
		patch, err := io.ReadAll(stdin)
		if err != nil {
			return fmt.Errorf("read patch input: %w", err)
		}
		return startTUI(patch, *noDiff)
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument: %s", flags.Arg(0))
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	repo, err := findRepository(cwd)
	if err == nil {
		patch, e := gitDiff(repo, *staged, *unstaged, *paths)
		if e != nil {
			return e
		}
		if !*staticOutput {
			return startTUI(patch, *noDiff)
		}
		_, e = io.Copy(stdout, bytes.NewReader(patch))
		return e
	}
	if !errors.Is(err, errNoRepository) {
		return err
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		return fmt.Errorf("read workspace %s: %w", cwd, err)
	}
	var repos []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(cwd, entry.Name())
		if root, findErr := findRepository(candidate); findErr == nil && root == candidate {
			repos = append(repos, root)
		}
	}
	sort.Strings(repos)
	var workspacePatch bytes.Buffer
	for _, root := range repos {
		patch, diffErr := gitDiff(root, *staged, *unstaged, *paths)
		if diffErr != nil {
			return diffErr
		}
		if len(patch) == 0 {
			continue
		}
		if _, err = fmt.Fprintf(&workspacePatch, "# Repository: %s\n", filepath.Base(root)); err != nil {
			return err
		}
		if _, err = workspacePatch.Write(patch); err != nil {
			return err
		}
	}
	if *staticOutput {
		_, err = io.Copy(stdout, &workspacePatch)
		return err
	}
	return startTUI(workspacePatch.Bytes(), *noDiff)
}

var errNoRepository = errors.New("no Git repository")

func findRepository(start string) (string, error) {
	current := filepath.Clean(start)
	for {
		gitPath := filepath.Join(current, ".git")
		if _, err := os.Stat(gitPath); err == nil {
			return current, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("inspect repository %s: %w", gitPath, err)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", errNoRepository
		}
		current = parent
	}
}

func gitDiff(repo string, staged, unstaged bool, paths string) ([]byte, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("Git is unavailable: %w", err)
	}
	var output []byte
	if !staged || unstaged {
		args := []string{"diff", "--no-ext-diff", "--no-color"}
		args = appendPathspecs(args, paths)
		part, err := runGit(repo, args...)
		if err != nil {
			return nil, err
		}
		output = append(output, part...)
	}
	if staged {
		args := []string{"diff", "--cached", "--no-ext-diff", "--no-color"}
		args = appendPathspecs(args, paths)
		part, err := runGit(repo, args...)
		if err != nil {
			return nil, err
		}
		output = append(output, part...)
	}
	if !staged && !unstaged {
		args := []string{"ls-files", "--others", "--exclude-standard", "-z"}
		if paths != "" {
			args = append(args, "--")
			for _, path := range strings.Split(paths, ",") {
				if path = strings.TrimSpace(path); path != "" {
					args = append(args, path)
				}
			}
		}
		untracked, err := runGit(repo, args...)
		if err != nil {
			return nil, err
		}
		for _, name := range bytes.Split(untracked, []byte{0}) {
			if len(name) == 0 {
				continue
			}
			file := filepath.Join(repo, string(name))
			info, statErr := os.Stat(file)
			if statErr != nil {
				return nil, fmt.Errorf("read untracked path %q: %w", string(name), statErr)
			}
			if !info.Mode().IsRegular() {
				continue
			}
			content, readErr := os.ReadFile(file)
			if readErr != nil {
				return nil, fmt.Errorf("read untracked file %q: %w", string(name), readErr)
			}
			if bytes.IndexByte(content, 0) >= 0 {
				continue
			}
			part, diffErr := runGitAllowDifference(repo, "diff", "--no-index", "--no-ext-diff", "--no-color", "--", os.DevNull, file)
			if diffErr != nil {
				return nil, diffErr
			}
			part = bytes.Replace(part, []byte("a"+filepath.ToSlash(os.DevNull)), []byte("a/"+filepath.ToSlash(string(name))), 1)
			part = bytes.Replace(part, []byte("b"+filepath.ToSlash(file)), []byte("b/"+filepath.ToSlash(string(name))), 1)
			part = bytes.Replace(part, []byte("--- "+filepath.ToSlash(os.DevNull)), []byte("--- /dev/null"), 1)
			output = append(output, part...)
		}
	}
	return output, nil
}

func appendPathspecs(args []string, paths string) []string {
	if paths == "" {
		return args
	}
	args = append(args, "--")
	for _, path := range strings.Split(paths, ",") {
		if path = strings.TrimSpace(path); path != "" {
			args = append(args, path)
		}
	}
	return args
}

func runGit(repo string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("git %s in %s: %s", strings.Join(args, " "), repo, message)
		}
		return nil, fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), repo, err)
	}
	return stdout.Bytes(), nil
}

func runGitAllowDifference(repo string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return stdout.Bytes(), nil
		}
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("git %s in %s: %s", strings.Join(args, " "), repo, message)
		}
		return nil, fmt.Errorf("git %s in %s: %w", strings.Join(args, " "), repo, err)
	}
	return stdout.Bytes(), nil
}
