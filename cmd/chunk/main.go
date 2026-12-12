package main

import (
	"bytes"
	"chunk/internal/cli"
	"chunk/internal/source"
	"chunk/internal/tui"
	"fmt"
	"io"
	"os"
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
		return tui.Start(patch, invocation.NoDiff)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve current directory: %w", err)
	}
	patch, err := source.LoadWorkspace(cwd, source.Options{Staged: invocation.Staged, Unstaged: invocation.Unstaged, Nested: invocation.Nested, Paths: invocation.Paths})
	if err != nil {
		return err
	}
	if invocation.Static {
		_, err = io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff)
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
	var patch []byte
	if invocation.Command == "diff" && len(invocation.Revisions) == 0 {
		patch, err = source.LoadWorkspace(cwd, source.Options{Staged: invocation.Staged, Nested: invocation.Nested})
	} else {
		repo, repoErr := source.FindRepository(cwd)
		if repoErr != nil {
			return fmt.Errorf("chunk %s needs a Git repository: %w", invocation.Command, repoErr)
		}
		patch, err = source.ReviewPatch(repo, source.Request{Command: invocation.Command, Revisions: invocation.Revisions, Pathspecs: invocation.Pathspecs, Staged: invocation.Staged})
	}
	if err != nil {
		return err
	}
	if invocation.Static {
		_, err := io.Copy(stdout, bytes.NewReader(patch))
		return err
	}
	return tui.Start(patch, invocation.NoDiff)
}
