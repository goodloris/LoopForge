package repo

import (
	"errors"
	"testing"
	"time"

	"agentflow/internal/domain"
)

// The version never goes back, so a runner comparing versions cannot keep a
// secret from before a clear.
func TestComposePreviewHostVersionOnlyGrows(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, ok := s.ComposePreviewHost(); ok {
		t.Fatal("unset host reported")
	}
	first, err := s.SetComposePreviewHost("r1", "http://{id}.example:8088", "secret-1", 7)
	if err != nil || first.Version != 1 || first.Secret != "secret-1" || first.UpdatedBy != 7 {
		t.Fatalf("first = %+v %v", first, err)
	}
	if err := s.ClearComposePreviewHost("r2", 7); !errors.Is(err, ErrPreviewHostChanged) {
		t.Fatalf("clear other runner = %v", err)
	}
	if _, err := s.RotateComposePreviewSecret("r2", "x", 7, false); !errors.Is(err, ErrPreviewHostChanged) {
		t.Fatalf("rotate other runner = %v", err)
	}
	if err := s.ClearComposePreviewHost("r1", 7); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ComposePreviewHost(); ok {
		t.Fatal("cleared host reported")
	}
	if _, err := s.RotateComposePreviewSecret("", "x", 7, false); !errors.Is(err, ErrPreviewHostChanged) {
		t.Fatalf("rotate without host = %v", err)
	}
	again, err := s.SetComposePreviewHost("r1", "http://{id}.example:8088", "secret-2", 7)
	if err != nil || again.Version != 3 || again.Secret != "secret-2" {
		t.Fatalf("set after clear = %+v %v", again, err)
	}
}

// SetComposePreviewEgress toggles the egress switch without bumping the
// version (the secret is unchanged) and refuses a runner that is not the
// current host.
func TestSetComposePreviewEgress(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	host, err := s.SetComposePreviewHost("r1", "http://{id}.example:8088", "secret-1", 7)
	if err != nil {
		t.Fatal(err)
	}
	if host.Egress {
		t.Fatal("new host should default to egress off")
	}
	on, err := s.SetComposePreviewEgress("r1", true, 9)
	if err != nil || !on.Egress || on.Version != host.Version {
		t.Fatalf("enable egress = %+v %v (version was %d)", on, err, host.Version)
	}
	if cur, ok := s.ComposePreviewHost(); !ok || !cur.Egress {
		t.Fatalf("egress not persisted: %+v", cur)
	}
	if _, err := s.SetComposePreviewEgress("r2", true, 9); !errors.Is(err, ErrPreviewHostChanged) {
		t.Fatalf("egress on other runner = %v", err)
	}
	off, err := s.SetComposePreviewEgress("r1", false, 9)
	if err != nil || off.Egress {
		t.Fatalf("disable egress = %+v %v", off, err)
	}
}

// A deploy claim never moves an environment that still lives on another
// runner; once it is destroyed there, the new runner may take it.
func TestClaimPreviewEnvironmentDeployRefusesOtherRunner(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	env := domain.PreviewEnvironment{ID: "pe-move", RunnerID: "runner-A", LastRunID: "run-1", Status: domain.PreviewEnvReady}
	if err := SeedPreviewEnvironment(s, env, ""); err != nil {
		t.Fatal(err)
	}
	next := domain.PreviewEnvironment{ID: "pe-move", RunnerID: "runner-B", LastRunID: "run-2"}
	stored, ok, err := s.ClaimPreviewEnvironmentDeploy(next, "n1", time.Now())
	if !errors.Is(err, ErrPreviewEnvOnOtherRunner) || ok || stored.RunnerID != "runner-A" || stored.Status != domain.PreviewEnvReady {
		t.Fatalf("claim on other runner = %+v %v %v", stored, ok, err)
	}
	env.Status = domain.PreviewEnvDestroyed
	if err := SeedPreviewEnvironment(s, env, ""); err != nil {
		t.Fatal(err)
	}
	if stored, ok, err := s.ClaimPreviewEnvironmentDeploy(next, "n2", time.Now()); err != nil || !ok || stored.RunnerID != "runner-B" {
		t.Fatalf("claim after destroy = %+v %v %v", stored, ok, err)
	}
}
