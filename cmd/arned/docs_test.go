package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/spf13/cobra"
)

// documentedArned matches a CLI invocation in prose or a shell block, e.g.
// "./bin/arned wallet new" or "arned migrate --status".
var documentedArned = regexp.MustCompile(`arned[ \t]+([a-z][a-z0-9-]*)(?:[ \t]+([a-z][a-z0-9-]*))?`)

// TestDocumentedCommandsExist fails when a guide names a command the CLI no
// longer has, so stale instructions break CI instead of users.
func TestDocumentedCommandsExist(t *testing.T) {
	root := root()
	top := map[string]*cobra.Command{}
	for _, c := range root.Commands() {
		top[c.Name()] = c
	}

	files, err := filepath.Glob("../../docs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../../README.md")

	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range documentedArned.FindAllStringSubmatch(string(raw), -1) {
			name := match[1]
			cmd, ok := top[name]
			if !ok {
				t.Errorf("%s: unknown command %q", file, name)
				continue
			}
			child := match[2]
			if child == "" || !cmd.HasSubCommands() {
				continue
			}
			if findCommand(cmd, child) == nil {
				t.Errorf("%s: unknown subcommand %q for %q", file, child, name)
			}
		}
	}
}

func findCommand(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}
