package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func TestPreviewNeedsRecreate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stateFound bool
		state      previewState
		egress     bool
		networks   map[string]bool
		want       bool
	}{
		{name: "fresh environment", egress: true},
		{name: "unchanged off", stateFound: true, networks: map[string]bool{"lf-x_default": true}},
		{name: "unchanged on", stateFound: true, state: previewState{AllowEgress: true}, egress: true, networks: map[string]bool{"lf-x_default": false}},
		{name: "switched on", stateFound: true, egress: true, networks: map[string]bool{"lf-x_default": true}, want: true},
		{name: "switched off", stateFound: true, state: previewState{AllowEgress: true}, networks: map[string]bool{"lf-x_default": false}, want: true},
		// The recorded switch decides when the networks are gone.
		{name: "switched on, no networks", stateFound: true, egress: true, want: true},
		{name: "switched off, no networks", stateFound: true, state: previewState{AllowEgress: true}, want: true},
		// An old state without allowEgress whose network is in fact not
		// internal (written by failed() before it recorded the switch).
		{name: "state disagrees with network", stateFound: true, networks: map[string]bool{"lf-x_default": false}, want: true},
		{name: "one repository network differs", stateFound: true, egress: true, state: previewState{AllowEgress: true},
			networks: map[string]bool{"lf-x_default": false, "lf-x_backend": true}, want: true},
	} {
		if got := previewNeedsRecreate(tc.stateFound, tc.state, tc.egress, tc.networks); got != tc.want {
			t.Errorf("%s: previewNeedsRecreate = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPreviewUpArgs(t *testing.T) {
	plain := previewUpArgs("lf-x", "/c.yaml", "/o.yaml", false)
	want := []string{"compose", "-p", "lf-x", "-f", "/c.yaml", "-f", "/o.yaml", "up", "-d", "--build", "--remove-orphans", "--wait", "--wait-timeout", previewWaitTimeoutSeconds}
	if !slices.Equal(plain, want) {
		t.Fatalf("up args = %v", plain)
	}
	if recreate := previewUpArgs("lf-x", "/c.yaml", "/o.yaml", true); !slices.Equal(recreate, append(want, "--force-recreate")) {
		t.Fatalf("recreate args = %v", recreate)
	}
}

func TestParsePreviewNetworks(t *testing.T) {
	got := parsePreviewNetworks("lf-x_default true\nlf-x_backend false\n\n")
	if len(got) != 2 || !got["lf-x_default"] || got["lf-x_backend"] {
		t.Fatalf("networks = %v", got)
	}
}

func TestPreviewUpCauses(t *testing.T) {
	build := strings.Repeat("#12 [app 4/5] RUN npm ci\n#12 added 812 packages\n", 200)
	out := build + ` Container lf-pe-x-db-1 Starting
 Container lf-pe-x-db-1 Healthy
 Container lf-pe-x-app-1 Started
container lf-pe-x-app-1 is unhealthy
`
	causes := previewUpCauses(out)
	if len(causes) != 1 || causes[0] != "container lf-pe-x-app-1 is unhealthy" {
		t.Fatalf("causes = %q", causes)
	}
	err := previewUpError(errors.New("exit status 1"), out)
	if first, _, _ := strings.Cut(err.Error(), "\n"); first != "docker compose up: container lf-pe-x-app-1 is unhealthy (exit status 1)" {
		t.Fatalf("first line = %q", first)
	}
	if strings.Contains(err.Error(), "npm ci") {
		t.Fatalf("build log in the reason: %s", err)
	}
	tail := previewUpTail(out)
	if !strings.HasPrefix(tail, "--- docker compose up output (tail) ---\n") || len(tail) > previewUpOutputLimit+64 || !strings.Contains(tail, "is unhealthy") {
		t.Fatalf("tail = %d bytes %q", len(tail), tail[:min(len(tail), 120)])
	}

	// Specific container reasons come before generic daemon errors.
	causes = previewUpCauses(`Error response from daemon: driver failed programming external connectivity
 ✘ Container lf-pe-x-migrate-1 Error
dependency failed to start: container lf-pe-x-db-1 exited (1)
`)
	if len(causes) != 3 || !strings.Contains(causes[0], "exited (1)") || !strings.HasPrefix(causes[1], "Error response from daemon") || causes[2] != "Container lf-pe-x-migrate-1 Error" {
		t.Fatalf("ordered causes = %q", causes)
	}
	// A build failure.
	causes = previewUpCauses("#9 ERROR: process \"/bin/sh -c npm ci\" did not complete successfully: exit code: 1\nfailed to solve: process \"/bin/sh -c npm ci\" did not complete successfully: exit code: 1\n")
	if len(causes) != 2 || !strings.HasPrefix(causes[0], "failed to solve") {
		t.Fatalf("build causes = %q", causes)
	}
	// Nothing recognised: the last line is the reason.
	if causes := previewUpCauses("pulling\nservice \"app\" refers to undefined network nope\n\n"); len(causes) != 1 || !strings.Contains(causes[0], "undefined network") {
		t.Fatalf("fallback causes = %q", causes)
	}
	if err := previewUpError(errors.New("exit status 1"), ""); err.Error() != "docker compose up (exit status 1)" {
		t.Fatalf("empty output error = %q", err)
	}
	long := "Error response from daemon: " + strings.Repeat("x", 1000)
	if causes := previewUpCauses(long); len(causes[0]) > previewCauseLineLimit+len("…") {
		t.Fatalf("cause not capped: %d", len(causes[0]))
	}
}

func TestParsePreviewContainers(t *testing.T) {
	raw := `[
 {"Id":"db1","Name":"/lf-x-db-1","RestartCount":0,"State":{"Status":"running","ExitCode":0,"Health":{"Status":"healthy"}},"Config":{"Labels":{"com.docker.compose.service":"db"}}},
 {"Id":"mig","Name":"/lf-x-migrate-1","RestartCount":0,"State":{"Status":"exited","ExitCode":0},"Config":{"Labels":{"com.docker.compose.service":"migrate"}}},
 {"Id":"app1","Name":"/lf-x-app-1","RestartCount":7,"State":{"Status":"restarting","ExitCode":1,"Health":{"Status":"unhealthy"}},"Config":{"Labels":{"com.docker.compose.service":"app"}}}
]`
	containers, err := parsePreviewContainers(raw)
	if err != nil || len(containers) != 3 {
		t.Fatalf("containers = %+v %v", containers, err)
	}
	if containers[0].Service != "app" || !containers[0].troubled() || containers[1].troubled() || containers[2].troubled() {
		t.Fatalf("order/troubled = %+v", containers)
	}
	if got := containers[0].summary(); got != "app (lf-x-app-1): restarting, health=unhealthy, restarts=7, exit=1" {
		t.Fatalf("summary = %q", got)
	}
	if got := containers[1].summary(); got != "db (lf-x-db-1): running, health=healthy, restarts=0" {
		t.Fatalf("summary = %q", got)
	}
	for _, c := range []previewContainer{
		{Status: "exited", ExitCode: 1}, {Status: "running", Health: "starting"}, {Status: "created"}, {Status: "running", OOMKilled: true},
	} {
		if !c.troubled() {
			t.Errorf("%+v not troubled", c)
		}
	}
	if _, err := parsePreviewContainers("nope"); err == nil {
		t.Fatal("bad JSON parsed")
	}
}

// A chatty healthy database must not push the failing app's lines out.
func TestPreviewLogReportPerContainer(t *testing.T) {
	app := previewContainer{Name: "lf-x-app-1", Service: "app", Status: "restarting", Health: "unhealthy", RestartCount: 3, ExitCode: 1}
	db := previewContainer{Name: "lf-x-db-1", Service: "db", Status: "running", Health: "healthy"}
	appLogs := strings.Repeat("boot\n", 50) + "Error: getaddrinfo ENOTFOUND db"
	dbLogs := strings.Repeat("LOG:  checkpoint complete: wrote 3 buffers\n", 500) + "LOG:  checkpoint starting: time"
	sections := []previewLogSection{
		{Header: "=== " + app.summary() + " ===", Body: appLogs, Weight: previewTroubledWeight},
		{Header: "=== " + db.summary() + " ===", Body: dbLogs, Weight: 1},
	}
	report := previewLogReport([]previewContainer{app, db}, sections, previewLogsLimit)
	if len(report) > previewLogsLimit {
		t.Fatalf("report %d bytes > %d", len(report), previewLogsLimit)
	}
	if !strings.HasPrefix(report, "--- containers ---\napp (lf-x-app-1): restarting, health=unhealthy, restarts=3, exit=1\ndb (lf-x-db-1): running") {
		t.Fatalf("status block: %q", report[:200])
	}
	// The app's logs are short enough to be kept whole; the db gets the rest.
	if !strings.Contains(report, appLogs) || !strings.Contains(report, "LOG:  checkpoint starting: time") {
		t.Fatalf("report lost a tail:\n%s", report)
	}
	if strings.Index(report, "=== app") > strings.Index(report, "=== db") {
		t.Fatal("troubled container not first")
	}
	// Both long: the troubled one gets the larger share, cut at a line.
	sections[0].Body = strings.Repeat("app line ENOTFOUND db\n", 1000)
	report = previewLogReport([]previewContainer{app, db}, sections, previewLogsLimit)
	appPart := report[strings.Index(report, "=== app"):strings.Index(report, "=== db")]
	dbPart := report[strings.Index(report, "=== db"):]
	if len(report) > previewLogsLimit || len(appPart) < 3*len(dbPart) {
		t.Fatalf("shares: report %d, app %d, db %d", len(report), len(appPart), len(dbPart))
	}
	if !strings.Contains(appPart, "===\napp line") {
		t.Fatalf("app tail not cut at a line: %q", appPart[:120])
	}
	// A tiny limit still holds.
	if tiny := previewLogReport([]previewContainer{app, db}, sections, 50); len(tiny) > 50 {
		t.Fatalf("tiny report %d bytes", len(tiny))
	}
}

func TestPreviewTailLines(t *testing.T) {
	if got := previewTailLines("a\nbb\nccc", 5); got != "ccc" {
		t.Fatalf("tail = %q", got)
	}
	if got := previewTailLines("abc", 10); got != "abc" {
		t.Fatalf("tail = %q", got)
	}
	if got := previewTailLines("abcdef", 3); got != "def" {
		t.Fatalf("tail = %q", got)
	}
	if got := previewTailLines("abc", 0); got != "" {
		t.Fatalf("tail = %q", got)
	}
}

// TestPreviewDockerEgressRecreate reproduces pe-3791ad33c9 against the local
// Docker daemon: an app reaching db by service name, deployed with egress
// off, then redeployed with egress on. Compose recreates the default network
// (internal flips) but only reconnects the containers, which then cannot
// resolve db; the deploy must recreate them. It also checks that a failing
// deploy names the unhealthy container first and keeps its logs although
// the healthy db is chatty. Needs busybox:1.36 and caddy:2.8:
//
//	LOOPFORGE_PREVIEW_DOCKER_TEST=1 go test ./internal/runner -run TestPreviewDockerEgressRecreate -v
func TestPreviewDockerEgressRecreate(t *testing.T) {
	if os.Getenv("LOOPFORGE_PREVIEW_DOCKER_TEST") != "1" {
		t.Skip("set LOOPFORGE_PREVIEW_DOCKER_TEST=1 to run against the local Docker daemon")
	}
	ctx := t.Context()
	id := time.Now().UnixNano() % 1_000_000_000
	root := t.TempDir()
	caddy := fmt.Sprintf("lf-caddy-pe-ir%d", id)
	caddyfile, _ := filepath.Abs("../../deploy/preview-edge/Caddyfile")
	routes := filepath.Join(root, "caddy", "routes")
	if err := os.MkdirAll(routes, 0o755); err != nil {
		t.Fatal(err)
	}
	docker(t, "run", "-d", "--name", caddy, "-v", caddyfile+":/etc/caddy/Caddyfile:ro", "-v", routes+":/etc/caddy/routes:ro", "caddy:2.8")
	defer exec.Command("docker", "rm", "-f", caddy).Run()
	d := &Daemon{cfg: Config{PreviewRoot: root, PreviewCaddy: caddy, PreviewAuthUpstream: "host.docker.internal:1"}}

	// app is healthy only while it reaches db by service name.
	repo, sha := previewComposeTestRepo(t, `x-loopool-preview: {service: app, port: 8080}
services:
  db:
    image: busybox:1.36
    command: ["httpd", "-f", "-p", "8080"]
    healthcheck: {test: ["CMD", "true"], interval: 1s, retries: 3}
  app:
    image: busybox:1.36
    depends_on: {db: {condition: service_healthy}}
    command: ["httpd", "-f", "-p", "8080"]
    healthcheck: {test: ["CMD", "ping", "-c", "1", "-W", "1", "db"], interval: 1s, retries: 5}
`)
	envID := fmt.Sprintf("pe-ir%d", id)
	project := previewProject(envID)
	defer d.previewTeardown(ctx, envID)
	inv := &domain.RunnerInvocation{Repositories: []domain.RunnerRepository{{CloneURL: repo, Ref: "main"}}}
	spec := domain.RunnerPreviewSpec{EnvID: envID, Host: envID + ".preview.test", Ref: "main", SHA: sha}
	if result, err := d.previewDeploy(ctx, inv, spec, previewCredential{}); err != nil || result.Status != domain.PreviewEnvReady {
		t.Fatalf("deploy with egress off: %+v %v", result, err)
	}
	appResolvesDB := func() bool {
		return exec.Command("docker", "exec", project+"-app-1", "ping", "-c", "1", "-W", "1", "db").Run() == nil
	}
	if !appResolvesDB() {
		t.Fatal("app cannot resolve db after the first deploy")
	}

	// The bug: `up` with the egress override but without --force-recreate.
	base := d.previewDir(envID)
	composeFile := filepath.Join(base, "src", ".loopool", "preview", "compose.yaml")
	overrideFile := filepath.Join(base, "override.yaml")
	override, err := previewComposeOverride(envID, previewComposeTarget{Service: "app", Port: 8080, Services: []string{"app", "db"}}, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overrideFile, override, 0o644); err != nil {
		t.Fatal(err)
	}
	upArgs := previewUpArgs(project, composeFile, overrideFile, false)
	upArgs[len(upArgs)-1] = "30" // --wait-timeout
	out, upErr := previewDocker(ctx, previewComposeEnv(envID, nil, os.Environ()), upArgs...)
	if upErr == nil && appResolvesDB() {
		t.Logf("compose kept DNS working without --force-recreate; the bug did not reproduce on this Docker:\n%s", out)
	} else {
		t.Logf("reproduced without --force-recreate: up err=%v, app resolves db=%v\n%s", upErr, appResolvesDB(), tailString(out, 400))
	}

	// The fix: the runner sees the switch change and recreates.
	spec.AllowEgress = true
	if result, err := d.previewDeploy(ctx, inv, spec, previewCredential{}); err != nil || result.Status != domain.PreviewEnvReady {
		t.Fatalf("deploy with egress on: %+v %v", result, err)
	}
	if !appResolvesDB() {
		t.Fatal("app cannot resolve db after the egress redeploy")
	}
	if internal := strings.TrimSpace(docker(t, "network", "inspect", "-f", "{{.Internal}}", project+"_default")); internal != "false" {
		t.Fatalf("default network internal = %s with egress on", internal)
	}
	// And back off.
	spec.AllowEgress = false
	if result, err := d.previewDeploy(ctx, inv, spec, previewCredential{}); err != nil || result.Status != domain.PreviewEnvReady {
		t.Fatalf("deploy with egress off again: %+v %v", result, err)
	}
	if !appResolvesDB() {
		t.Fatal("app cannot resolve db after switching egress off")
	}
	if result, err := d.previewTeardown(ctx, envID); err != nil || result.Status != domain.PreviewEnvDestroyed {
		t.Fatalf("teardown: %+v %v", result, err)
	}

	// A failing deploy: the reason first, the app's logs kept.
	failRepo, failSHA := previewComposeTestRepo(t, `x-loopool-preview: {service: app, port: 8080}
services:
  db:
    image: busybox:1.36
    command: ["sh", "-c", "while true; do i=0; while [ $$i -lt 50 ]; do echo 'LOG:  checkpoint complete: wrote 3 buffers (0.0%); 0 WAL file(s) added'; i=$$((i+1)); done; sleep 0.2; done"]
    healthcheck: {test: ["CMD", "true"], interval: 1s, retries: 3}
  app:
    image: busybox:1.36
    depends_on: {db: {condition: service_healthy}}
    command: ["sh", "-c", "while true; do echo 'Error: getaddrinfo ENOTFOUND db'; sleep 1; done"]
    healthcheck: {test: ["CMD", "false"], interval: 1s, retries: 2}
`)
	failID := fmt.Sprintf("pe-if%d", id)
	defer d.previewTeardown(ctx, failID)
	failInv := &domain.RunnerInvocation{Repositories: []domain.RunnerRepository{{CloneURL: failRepo, Ref: "main"}}}
	result, err := d.previewDeploy(ctx, failInv, domain.RunnerPreviewSpec{EnvID: failID, Host: failID + ".preview.test", Ref: "main", SHA: failSHA, AllowEgress: true}, previewCredential{})
	if err == nil || result.Status != domain.PreviewEnvFailed {
		t.Fatalf("failing deploy: %+v %v", result, err)
	}
	msg := err.Error()
	first, _, _ := strings.Cut(msg, "\n")
	t.Logf("failed deploy error (%d bytes), first line: %s", len(msg), first)
	if !strings.Contains(first, "container "+previewProject(failID)+"-app-1 is unhealthy") {
		t.Fatalf("first line = %q\n%s", first, msg)
	}
	if !strings.Contains(result.LogsTail, "app ("+previewProject(failID)+"-app-1): running, health=unhealthy") ||
		!strings.Contains(result.LogsTail, "getaddrinfo ENOTFOUND db") || len(result.LogsTail) > previewLogsLimit {
		t.Fatalf("logs tail (%d bytes):\n%s", len(result.LogsTail), result.LogsTail)
	}
	if !strings.Contains(msg, "getaddrinfo ENOTFOUND db") {
		t.Fatalf("error lost the app logs:\n%s", msg)
	}
	var state previewState
	if raw, _ := os.ReadFile(filepath.Join(d.previewDir(failID), "state.json")); !strings.Contains(string(raw), `"allowEgress":true`) {
		t.Fatalf("failed state does not record egress: %s %+v", raw, state)
	}
	if result, err := d.previewTeardown(ctx, failID); err != nil || result.Status != domain.PreviewEnvDestroyed {
		t.Fatalf("teardown: %+v %v", result, err)
	}
}

// previewComposeTestRepo is a local repository whose preview compose file is
// compose.
func previewComposeTestRepo(t *testing.T, compose string) (string, string) {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	writeFile(t, filepath.Join(repo, ".loopool/preview/compose.yaml"), compose)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	sha, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	return repo, strings.TrimSpace(string(sha))
}
