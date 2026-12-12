package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func parse(t *testing.T, args ...string) (Invocation, error) {
	t.Helper()
	return Parse(args, io.Discard)
}

func TestParseRoutesSubcommands(t *testing.T) {
	for _, command := range []string{"diff", "show"} {
		invocation, err := parse(t, command, "--static")
		if err != nil || invocation.Command != command || !invocation.Static {
			t.Fatalf("%s: invocation=%#v err=%v", command, invocation, err)
		}
	}
	invocation, err := parse(t)
	if err != nil || invocation.Command != "" {
		t.Fatalf("root: invocation=%#v err=%v", invocation, err)
	}
}

func TestParseRootFlags(t *testing.T) {
	invocation, err := parse(t, "--static", "--staged", "--nested", "--paths", "a,b")
	if err != nil {
		t.Fatal(err)
	}
	if !invocation.Static || !invocation.Staged || !invocation.Nested || invocation.Paths != "a,b" {
		t.Fatalf("root flags not parsed: %#v", invocation)
	}
	if invocation, err = parse(t, "--version"); err != nil || !invocation.ShowVersion {
		t.Fatalf("version: %#v err=%v", invocation, err)
	}
	if invocation, err = parse(t, "--help"); err != nil || !invocation.ShowHelp {
		t.Fatalf("help: %#v err=%v", invocation, err)
	}
}

func TestParseReviewRevisionsAndPathspecs(t *testing.T) {
	invocation, err := parse(t, "diff", "HEAD~1", "HEAD", "--", "one.txt", "two.txt")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(invocation.Revisions, ",") != "HEAD~1,HEAD" || strings.Join(invocation.Pathspecs, ",") != "one.txt,two.txt" {
		t.Fatalf("revision/pathspec split wrong: %#v", invocation)
	}
	if invocation, err = parse(t, "diff", "--staged", "--nested", "--static"); err != nil {
		t.Fatal(err)
	}
	if !invocation.Staged || !invocation.Nested || !invocation.Static {
		t.Fatalf("diff options not parsed: %#v", invocation)
	}
	if invocation, err = parse(t, "diff", "--help"); err != nil || invocation.HelpCommand != "diff" {
		t.Fatalf("subcommand help: %#v err=%v", invocation, err)
	}
}

func TestParseRejectsInvalidCombinations(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"static with no-diff":       {[]string{"--static", "--no-diff"}, "--static cannot be combined with --no-diff"},
		"patch with repository":     {[]string{"--patch", "--staged"}, "--patch cannot be combined with repository options"},
		"unexpected argument":       {[]string{"extra"}, "unexpected argument: extra"},
		"too many diff revisions":   {[]string{"diff", "a", "b", "c"}, "chunk diff accepts at most two revisions"},
		"staged diff with revision": {[]string{"diff", "--staged", "a"}, "chunk diff --staged cannot be combined with revisions"},
		"show staged":               {[]string{"show", "--staged"}, "unknown option for chunk show: --staged"},
		"too many show revisions":   {[]string{"show", "a", "b"}, "chunk show accepts at most one revision"},
		"unknown diff option":       {[]string{"diff", "--bogus"}, "unknown option for chunk diff: --bogus"},
		"unknown root option":       {[]string{"--bogus"}, "flag provided but not defined"},
	}
	for name, testCase := range cases {
		var stderr bytes.Buffer
		if _, err := Parse(testCase.args, &stderr); err == nil || !strings.Contains(err.Error(), testCase.want) {
			t.Errorf("%s: err = %v, want containing %q", name, err, testCase.want)
		}
	}
}

func TestUsageTexts(t *testing.T) {
	if !strings.Contains(Usage(), "Usage: chunk [diff|show]") {
		t.Fatalf("root usage wrong: %q", Usage())
	}
	if !strings.Contains(SubcommandUsage("diff"), "--nested") || strings.Contains(SubcommandUsage("show"), "--staged") {
		t.Fatal("subcommand usage texts are wrong")
	}
}
