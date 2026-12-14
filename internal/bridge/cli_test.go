package bridge

import (
	"io"
	"testing"
)

func TestParseFlagsToleratesHostChannelFlags(t *testing.T) {
	// crushrc passes `--args mcp --channel true`; the trailing tokens reach
	// chunk verbatim and must never abort startup.
	opts, help, err := parseFlags([]string{"--channel", "true"}, io.Discard)
	if err != nil {
		t.Fatalf("--channel must not abort startup: %v", err)
	}
	if help {
		t.Fatal("help set without asking")
	}
	opts, _, err = parseFlags([]string{"--channel=true", "--author", "claude"}, io.Discard)
	if err != nil || opts.Author != "claude" {
		t.Fatalf("opts = %+v err %v", opts, err)
	}
	if _, _, err := parseFlags([]string{"--nonsense"}, io.Discard); err == nil {
		t.Fatal("unknown flags should still be rejected")
	}
}
