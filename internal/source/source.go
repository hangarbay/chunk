// Package source loads review changesets from Git working trees,
// repositories, and revisions.
package source

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Options selects which working-tree changes to load.
type Options struct {
	Staged   bool
	Unstaged bool
	Nested   bool
	Paths    string
}

// Request describes a diff or show review target.
type Request struct {
	Command   string
	Revisions []string
	Pathspecs []string
	Staged    bool
}

// LoadWorkspace returns the aggregated working-tree patch for the
// repositories discovered from cwd, containing repository first.
func LoadWorkspace(cwd string, options Options) ([]byte, error) {
	repos, err := discoverRepositories(cwd, options.Nested)
	if err != nil {
		return nil, err
	}
	return aggregate(cwd, repos, func(root string) ([]byte, error) {
		return gitDiff(root, options.Staged, options.Unstaged, options.Paths)
	})
}

// ReviewWorkspace returns the aggregated diff or show patch for the
// repositories discovered from cwd: the enclosing repository when inside
// one, otherwise each immediate child repository.
func ReviewWorkspace(cwd string, request Request) ([]byte, error) {
	repos, err := discoverRepositories(cwd, false)
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, ErrNoRepository
	}
	return aggregate(cwd, repos, func(root string) ([]byte, error) {
		return ReviewPatch(root, request)
	})
}

func aggregate(cwd string, repos []string, load func(root string) ([]byte, error)) ([]byte, error) {
	if len(repos) == 0 {
		return nil, nil
	}
	if len(repos) == 1 {
		return load(repos[0])
	}
	var output bytes.Buffer
	for _, root := range repos {
		patch, err := load(root)
		if err != nil {
			return nil, err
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
	repo, err := FindRepository(cwd)
	if err == nil {
		if !nested {
			return []string{repo}, nil
		}
		return append([]string{repo}, nestedRepositories(repo, 0)...), nil
	}
	if !errors.Is(err, ErrNoRepository) {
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
		if root, findErr := FindRepository(candidate); findErr == nil && root == candidate {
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

// ErrNoRepository reports that no Git repository encloses the requested path
// and no immediate child repository was discovered.
var ErrNoRepository = errors.New("no Git repository")

// ReviewPatch loads the patch for a diff or show request within repo.
func ReviewPatch(repo string, request Request) ([]byte, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, fmt.Errorf("Git is unavailable: %w", err)
	}
	var args []string
	switch request.Command {
	case "diff":
		args = []string{"diff", "--no-ext-diff", "--no-color"}
		if request.Staged {
			args = append(args, "--cached")
		}
		args = append(args, request.Revisions...)
	case "show":
		ref := "HEAD"
		if len(request.Revisions) > 0 {
			ref = request.Revisions[0]
		}
		args = []string{"show", "--no-ext-diff", "--no-color", ref}
	}
	if len(request.Pathspecs) > 0 {
		args = append(args, "--")
		args = append(args, request.Pathspecs...)
	}
	return runGit(repo, args...)
}

// FindRepository walks upward from start to the nearest Git repository root.
func FindRepository(start string) (string, error) {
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
			return "", ErrNoRepository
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
