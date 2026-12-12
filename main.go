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
	if len(args) > 0 && (args[0] == "diff" || args[0] == "show") {
		return runReviewCommand(args[0], args[1:], stdout, stderr)
	}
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
	nested := flags.Bool("nested", false, "also review repositories nested inside discovered repositories")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		_, err := fmt.Fprintln(stdout, version)
		return err
	}
	if *showHelp {
		_, err := fmt.Fprintln(stdout, "Usage: chunk [diff|show] [revision...] [-- <pathspec...>] [--staged] [--nested] [--static] [--no-diff]\n       chunk [--static] [--no-diff] [--staged|--unstaged] [--nested] [--paths path,...] [--patch]\ndiff reviews working-tree, staged, or revision changes; show reviews a commit (HEAD by default). Without arguments, open the colored TUI. --nested aggregates repositories nested inside the loaded ones; --static prints the patch; --patch reads a unified patch from stdin.")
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
	patch, err := loadWorkspacePatch(cwd, sourceOptions{staged: *staged, unstaged: *unstaged, nested: *nested, paths: *paths})
	if err != nil {
		return err
	}
	if *staticOutput {
		_, err = io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return startTUI(patch, *noDiff)
}

type sourceOptions struct {
	staged   bool
	unstaged bool
	nested   bool
	paths    string
}

func loadWorkspacePatch(cwd string, options sourceOptions) ([]byte, error) {
	repos, err := discoverRepositories(cwd, options.nested)
	if err != nil {
		return nil, err
	}
	if len(repos) <= 1 {
		if len(repos) == 0 {
			return nil, nil
		}
		return gitDiff(repos[0], options.staged, options.unstaged, options.paths)
	}
	var output bytes.Buffer
	for _, root := range repos {
		patch, diffErr := gitDiff(root, options.staged, options.unstaged, options.paths)
		if diffErr != nil {
			return nil, diffErr
		}
		if len(patch) == 0 {
			continue
		}
		if _, err = fmt.Fprintf(&output, "# Repository: %s\n", repositoryLabel(cwd, root)); err != nil {
			return nil, err
		}
		if _, err = output.Write(patch); err != nil {
			return nil, err
		}
	}
	return output.Bytes(), nil
}

func discoverRepositories(cwd string, nested bool) ([]string, error) {
	repo, err := findRepository(cwd)
	if err == nil {
		if !nested {
			return []string{repo}, nil
		}
		return append([]string{repo}, nestedRepositories(repo, 0)...), nil
	}
	if !errors.Is(err, errNoRepository) {
		return nil, err
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		return nil, fmt.Errorf("read workspace %s: %w", cwd, err)
	}
	var repos []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(cwd, entry.Name())
		if root, findErr := findRepository(candidate); findErr == nil && root == candidate {
			repos = append(repos, root)
			if nested {
				repos = append(repos, nestedRepositories(root, 0)...)
			}
		}
	}
	sort.Strings(repos)
	return repos, nil
}

const nestedScanDepth = 6

func nestedRepositories(root string, depth int) []string {
	if depth >= nestedScanDepth {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var found []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || skipDiscovery(name) {
			continue
		}
		child := filepath.Join(root, name)
		if isRepositoryRoot(child) {
			found = append(found, child)
		}
		found = append(found, nestedRepositories(child, depth+1)...)
	}
	sort.Strings(found)
	return found
}

func skipDiscovery(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "dist":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func isRepositoryRoot(path string) bool {
	_, err := os.Lstat(filepath.Join(path, ".git"))
	return err == nil
}

func repositoryLabel(cwd, root string) string {
	if relative, err := filepath.Rel(cwd, root); err == nil && relative != "." && !strings.HasPrefix(relative, "..") {
		return relative
	}
	return filepath.Base(root)
}

var errNoRepository = errors.New("no Git repository")

type reviewRequest struct {
	refs   []string
	paths  []string
	staged bool
	nested bool
	static bool
	noDiff bool
}

func runReviewCommand(command string, args []string, stdout, stderr io.Writer) error {
	request, help, err := parseReviewArgs(command, args)
	if err != nil {
		return err
	}
	if help {
		_, err := io.WriteString(stdout, reviewUsage(command))
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	var patch []byte
	if command == "diff" && len(request.refs) == 0 {
		patch, err = loadWorkspacePatch(cwd, sourceOptions{staged: request.staged, nested: request.nested})
	} else {
		var repo string
		repo, err = findRepository(cwd)
		if err != nil {
			return fmt.Errorf("chunk %s needs a Git repository: %w", command, err)
		}
		patch, err = reviewPatch(repo, command, request)
	}
	if err != nil {
		return err
	}
	if request.static {
		_, err := io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return startTUI(patch, request.noDiff)
}

func parseReviewArgs(command string, args []string) (reviewRequest, bool, error) {
	var request reviewRequest
	endOfRefs := false
	for _, argument := range args {
		switch {
		case endOfRefs:
			request.paths = append(request.paths, argument)
		case argument == "--":
			endOfRefs = true
		case argument == "-h" || argument == "--help":
			return request, true, nil
		case argument == "--static":
			request.static = true
		case argument == "--no-diff":
			request.noDiff = true
		case argument == "--staged" && command == "diff":
			request.staged = true
		case argument == "--nested" && command == "diff":
			request.nested = true
		case strings.HasPrefix(argument, "-"):
			return request, false, fmt.Errorf("unknown option for chunk %s: %s", command, argument)
		default:
			request.refs = append(request.refs, argument)
		}
	}
	switch {
	case command == "diff" && request.staged && len(request.refs) > 0:
		return request, false, errors.New("chunk diff --staged cannot be combined with revisions")
	case command == "diff" && len(request.refs) > 2:
		return request, false, errors.New("chunk diff accepts at most two revisions")
	case command == "show" && len(request.refs) > 1:
		return request, false, errors.New("chunk show accepts at most one revision")
	}
	return request, false, nil
}

func reviewPatch(repo, command string, request reviewRequest) ([]byte, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("Git is unavailable: %w", err)
	}
	var args []string
	switch command {
	case "diff":
		args = []string{"diff", "--no-ext-diff", "--no-color"}
		if request.staged {
			args = append(args, "--cached")
		}
		args = append(args, request.refs...)
	case "show":
		ref := "HEAD"
		if len(request.refs) > 0 {
			ref = request.refs[0]
		}
		args = []string{"show", "--no-ext-diff", "--no-color", ref}
	}
	if len(request.paths) > 0 {
		args = append(args, "--")
		args = append(args, request.paths...)
	}
	return runGit(repo, args...)
}

func reviewUsage(command string) string {
	if command == "show" {
		return "Usage: chunk show [target] [-- <pathspec...>] [--static] [--no-diff]\nReview the last commit or a given target.\n"
	}
	return "Usage: chunk diff [target] [-- <pathspec...>] [--staged] [--nested] [--static] [--no-diff]\nReview working tree changes, staged changes, or a revision comparison. --nested also reviews repositories nested inside the loaded ones.\n"
}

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
