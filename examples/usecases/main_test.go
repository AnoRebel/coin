package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/anorebel/coin/examples/internal/stage"
)

// TestStories plays every story against a node built from this checkout.
func TestStories(t *testing.T) {
	arned := filepath.Join(t.TempDir(), "arned")
	if out, err := exec.Command("go", "build", "-o", arned, "../../cmd/arned").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, scene := range scenes {
		t.Run(scene.ID, func(t *testing.T) {
			t.Parallel()
			if err := stage.Run(t.Context(), "127.0.0.1:0", arned, true, scene); err != nil {
				t.Fatal(err)
			}
		})
	}
}
