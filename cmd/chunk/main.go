package main

import (
	"bytes"
	"chunk/internal/cli"
	"chunk/internal/source"
	"chunk/internal/tui"
	"fmt"
	"io"
	"os"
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
	invocation, err := cli.Parse(args, stderr)
	if err != nil {
		return err
	}
	switch {
	case invocation.ShowVersion:
		_, err := fmt.Fprintln(stdout, version)
		return err
	case invocation.ShowHelp:
		_, err := fmt.Fprintln(stdout, cli.Usage())
		return err
	case invocation.Command != "":
		return runReview(invocation, stdout)
	case invocation.Patch:
		if invocation.Static {
			_, err := io.Copy(stdout, stdin)
			return err
		}
		patch, readErr := io.ReadAll(stdin)
		if readErr != nil {
			return fmt.Errorf("read patch input: %w", readErr)
		}
		return tui.Start(patch, invocation.NoDiff, nil, tui.ReviewTarget{})
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	options := source.Options{Staged: invocation.Staged, Unstaged: invocation.Unstaged, Nested: invocation.Nested, Paths: invocation.Paths}
	patch, err := source.LoadWorkspace(cwd, options)
	if err != nil {
		return err
	}
	if invocation.Static {
		_, err = io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff, func() ([]byte, error) { return source.LoadWorkspace(cwd, options) },
		tui.ReviewTarget{RepoRoot: cwd, DiffKey: workspaceKey(invocation)})
}

func workspaceKey(invocation cli.Invocation) string {
	key := "diff"
	if invocation.Staged {
		key += " --staged"
	}
	if invocation.Paths != "" {
		key += " -- " + invocation.Paths
	}
	return key
}

func reviewKey(invocation cli.Invocation) string {
	parts := append([]string{invocation.Command}, invocation.Revisions...)
	if len(invocation.Pathspecs) > 0 {
		parts = append(append(parts, "--"), invocation.Pathspecs...)
	}
	return strings.Join(parts, " ")
}

func runReview(invocation cli.Invocation, stdout io.Writer) error {
	if invocation.HelpCommand != "" {
		_, err := io.WriteString(stdout, cli.SubcommandUsage(invocation.HelpCommand))
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	var load func() ([]byte, error)
	target := tui.ReviewTarget{RepoRoot: cwd, DiffKey: workspaceKey(invocation)}
	if invocation.Command == "diff" && len(invocation.Revisions) == 0 {
		options := source.Options{Staged: invocation.Staged, Nested: invocation.Nested}
		load = func() ([]byte, error) { return source.LoadWorkspace(cwd, options) }
	} else {
		repo, repoErr := source.FindRepository(cwd)
		if repoErr != nil {
			return fmt.Errorf("chunk %s needs a Git repository: %w", invocation.Command, repoErr)
		}
		request := source.Request{Command: invocation.Command, Revisions: invocation.Revisions, Pathspecs: invocation.Pathspecs, Staged: invocation.Staged}
		load = func() ([]byte, error) { return source.ReviewPatch(repo, request) }
		target = tui.ReviewTarget{RepoRoot: repo, DiffKey: reviewKey(invocation)}
	}
	patch, err := load()
	if err != nil {
		return err
	}
	if invocation.Static {
		_, err := io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff, load, target)
}
