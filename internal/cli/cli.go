// Package cli parses chunk command lines into validated invocations.
// It owns argument shape, conflicts, and usage text only; loading review
// sources and rendering output stay with the caller.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// Invocation is the parsed form of a chunk command line.
type Invocation struct {
	// Command is "", "diff", "show", "mcp", or "session".
	Command string
	// Rest holds unhandled arguments for subcommands that parse their own
	// flags (mcp, session).
	Rest []string
	// HelpCommand is non-empty when a subcommand's own help was requested.
	HelpCommand string
	ShowVersion bool
	ShowHelp    bool
	Patch       bool
	Static      bool
	NoDiff      bool
	Staged      bool
	Unstaged    bool
	Nested      bool
	// Paths is the comma-separated root --paths filter.
	Paths string
	// Revisions and Pathspecs belong to diff and show.
	Revisions []string
	Pathspecs []string
}

// Parse routes args to the matching subcommand parser or the root flag set
// and rejects invalid combinations. Flag usage errors are written to stderr.
func Parse(args []string, stderr io.Writer) (Invocation, error) {
	if len(args) > 0 && args[0] == "mcp" {
		return Invocation{Command: "mcp", Rest: args[1:]}, nil
	}
	if len(args) > 0 && args[0] == "session" {
		return Invocation{Command: "session", Rest: args[1:]}, nil
	}
	if len(args) > 0 && (args[0] == "diff" || args[0] == "show") {
		return parseReview(args[0], args[1:])
	}
	return parseRoot(args, stderr)
}

func parseRoot(args []string, stderr io.Writer) (Invocation, error) {
	var invocation Invocation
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
		return invocation, err
	}
	invocation = Invocation{
		ShowVersion: *showVersion,
		ShowHelp:    *showHelp,
		Patch:       *patchInput,
		NoDiff:      *noDiff,
		Static:      *staticOutput,
		Paths:       *paths,
		Staged:      *staged,
		Unstaged:    *unstaged,
		Nested:      *nested,
	}
	if invocation.ShowVersion || invocation.ShowHelp {
		return invocation, nil
	}
	if invocation.Static && invocation.NoDiff {
		return invocation, errors.New("--static cannot be combined with --no-diff")
	}
	if invocation.Patch {
		if flags.NArg() != 0 || invocation.Staged || invocation.Unstaged || invocation.Paths != "" {
			return invocation, errors.New("--patch cannot be combined with repository options")
		}
		return invocation, nil
	}
	if flags.NArg() != 0 {
		return invocation, fmt.Errorf("unexpected argument: %s", flags.Arg(0))
	}
	return invocation, nil
}

func parseReview(command string, args []string) (Invocation, error) {
	invocation := Invocation{Command: command}
	endOfRevisions := false
	for _, argument := range args {
		switch {
		case endOfRevisions:
			invocation.Pathspecs = append(invocation.Pathspecs, argument)
		case argument == "--":
			endOfRevisions = true
		case argument == "-h" || argument == "--help":
			invocation.HelpCommand = command
			return invocation, nil
		case argument == "--static":
			invocation.Static = true
		case argument == "--no-diff":
			invocation.NoDiff = true
		case argument == "--staged" && command == "diff":
			invocation.Staged = true
		case argument == "--nested" && command == "diff":
			invocation.Nested = true
		case strings.HasPrefix(argument, "-"):
			return invocation, fmt.Errorf("unknown option for chunk %s: %s", command, argument)
		default:
			invocation.Revisions = append(invocation.Revisions, argument)
		}
	}
	switch {
	case command == "diff" && invocation.Staged && len(invocation.Revisions) > 0:
		return invocation, errors.New("chunk diff --staged cannot be combined with revisions")
	case command == "diff" && len(invocation.Revisions) > 2:
		return invocation, errors.New("chunk diff accepts at most two revisions")
	case command == "show" && len(invocation.Revisions) > 1:
		return invocation, errors.New("chunk show accepts at most one revision")
	}
	return invocation, nil
}

// Usage returns the root help text.
func Usage() string {
	return "Usage: chunk [diff|show] [revision...] [-- <pathspec...>] [--staged] [--nested] [--static] [--no-diff]\n       chunk [--static] [--no-diff] [--staged|--unstaged] [--nested] [--paths path,...] [--patch]\n       chunk mcp [--session id] [--repo path] [--author name] [--store path] [--log path]\ndiff reviews working-tree, staged, or revision changes; show reviews a commit (HEAD by default). Without arguments, open the colored TUI. --nested aggregates repositories nested inside the loaded ones; --static prints the patch; --patch reads a unified patch from stdin. mcp serves the review to an agent chat as an MCP stdio bridge."
}

// SubcommandUsage returns the help text for the diff or show subcommand.
func SubcommandUsage(command string) string {
	if command == "mcp" {
		return "Usage: chunk mcp [--session <id>] [--repo <path>] [--author <name>] [--store <path>] [--log <path>]\nBridge one agent chat to the live chunk review session over MCP stdio. Sessions are discovered from the session store by exact git work-tree root of the working directory (or --repo); --session pins one id. stdout carries protocol traffic only.\n"
	}
	if command == "show" {
		return "Usage: chunk show [target] [-- <pathspec...>] [--static] [--no-diff]\nReview the last commit or a given target.\n"
	}
	return "Usage: chunk diff [target] [-- <pathspec...>] [--staged] [--nested] [--static] [--no-diff]\nReview working tree changes, staged changes, or a revision comparison. --nested also reviews repositories nested inside the loaded ones.\n"
}
