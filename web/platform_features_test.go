package web

import (
	"os/exec"
	"testing"
)

func TestPlatformFeaturesInteraction(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "platform_features_test.js").CombinedOutput(); err != nil {
		t.Fatalf("platform features interaction: %v\n%s", err, out)
	}
}
