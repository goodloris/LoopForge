package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Recreate decision and failure diagnostics for compose preview deploys.

const (
	// previewUpOutputLimit caps the `docker compose up` output kept in a
	// failed deploy's error; it is mostly build log, so it goes last.
	previewUpOutputLimit = 1500
	// Lines read per container; the byte budget below decides what is kept.
	previewLogsTailTroubled = "200"
	previewLogsTailHealthy  = "40"
	// A troubled container's logs get this many times a healthy one's share.
	previewTroubledWeight = 4
	previewCauseLines     = 6
	previewCauseLineLimit = 300
)

// previewNeedsRecreate reports whether `up` must recreate the containers.
// Compose removes and recreates a network whose internal flag changed but
// only reconnects the running containers to the new one, and they lose
// service-name DNS (getaddrinfo ENOTFOUND db) until recreated. networks maps
// the project's existing networks to their internal flag, the ground truth
// that also covers state files written without the egress switch; the
// recorded switch covers an environment whose networks are already gone.
func previewNeedsRecreate(stateFound bool, state previewState, allowEgress bool, networks map[string]bool) bool {
	for _, internal := range networks {
		if internal == allowEgress {
			return true
		}
	}
	return stateFound && state.AllowEgress != allowEgress
}

// previewUpArgs is the `docker compose up` command of a deploy.
func previewUpArgs(project, composeFile, overrideFile string, recreate bool) []string {
	args := []string{"compose", "-p", project, "-f", composeFile, "-f", overrideFile,
		"up", "-d", "--build", "--remove-orphans", "--wait", "--wait-timeout", previewWaitTimeoutSeconds}
	if recreate {
		args = append(args, "--force-recreate")
	}
	return args
}

// previewProjectNetworks returns the project's compose networks (not the
// external edge network) and whether each is internal.
func previewProjectNetworks(ctx context.Context, project string) (map[string]bool, error) {
	ids, err := previewDockerStdout(ctx, nil, "network", "ls", "-q", "--filter", "label=com.docker.compose.project="+project)
	if err != nil {
		return nil, fmt.Errorf("docker network ls: %w", err)
	}
	if len(strings.Fields(ids)) == 0 {
		return nil, nil
	}
	out, err := previewDockerStdout(ctx, nil, append([]string{"network", "inspect", "-f", "{{.Name}} {{.Internal}}"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, fmt.Errorf("docker network inspect: %w", err)
	}
	return parsePreviewNetworks(out), nil
}

func parsePreviewNetworks(out string) map[string]bool {
	networks := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if name, internal, ok := strings.Cut(strings.TrimSpace(line), " "); ok && name != "" {
			networks[name] = internal == "true"
		}
	}
	return networks
}

// previewCausePatterns match the lines of `docker compose up` output that
// say why it failed.
var previewCausePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bcontainer \S+ (is unhealthy|exited \(\d+\)|has run out of memory)`),
	regexp.MustCompile(`(?i)dependency failed to start`),
	regexp.MustCompile(`(?i)didn't complete successfully`),
	regexp.MustCompile(`(?i)error response from daemon`),
	regexp.MustCompile(`(?i)failed to solve`),
	regexp.MustCompile(`(?i)pull access denied|manifest unknown|error pulling`),
	regexp.MustCompile(`\bContainer \S+\s+Error\b`),
	regexp.MustCompile(`(^|\s)ERROR(:|\s\[)`),
}

// previewUpCauses extracts the failure reasons from `docker compose up`
// output, most specific first and deduplicated. Without a recognised line
// the last non-empty line stands in, which is where compose prints its error.
func previewUpCauses(out string) []string {
	var causes []string
	last := ""
	lines := strings.Split(out, "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "✘!✔⠿ "))
		if line == "" {
			continue
		}
		last = line
		for _, pattern := range previewCausePatterns {
			if pattern.MatchString(line) {
				if len(line) > previewCauseLineLimit {
					line = line[:previewCauseLineLimit] + "…"
				}
				if !slices.Contains(causes, line) {
					causes = append(causes, line)
				}
				break
			}
		}
	}
	// The most specific reasons first: a named unhealthy/exited container
	// is what the user acts on; the generic daemon and build errors follow.
	slices.SortStableFunc(causes, func(a, b string) int { return previewCauseRank(a) - previewCauseRank(b) })
	if len(causes) > previewCauseLines {
		causes = causes[:previewCauseLines]
	}
	if len(causes) == 0 && last != "" {
		if len(last) > previewCauseLineLimit {
			last = last[:previewCauseLineLimit] + "…"
		}
		causes = []string{last}
	}
	return causes
}

func previewCauseRank(line string) int {
	for i, pattern := range previewCausePatterns {
		if pattern.MatchString(line) {
			return i
		}
	}
	return len(previewCausePatterns)
}

// previewUpError is the error of a failed `docker compose up`: the reason on
// the first line, further reasons after it.
func previewUpError(upErr error, upOut string) error {
	causes := previewUpCauses(upOut)
	var b strings.Builder
	b.WriteString("docker compose up")
	if len(causes) > 0 {
		b.WriteString(": " + causes[0])
	}
	fmt.Fprintf(&b, " (%v)", upErr)
	for _, cause := range causes[min(1, len(causes)):] {
		b.WriteString("\n  - " + cause)
	}
	return fmt.Errorf("%s", b.String())
}

// previewUpTail is the shortened end of `docker compose up` output, placed
// after the reason and the container logs in a failed deploy's error.
func previewUpTail(upOut string) string {
	tail := strings.TrimSpace(upOut)
	if tail == "" {
		return ""
	}
	return "--- docker compose up output (tail) ---\n" + previewTailLines(tail, previewUpOutputLimit)
}

// previewContainer is what a failure report shows of one container.
type previewContainer struct {
	ID, Name, Service, Status, Health string
	RestartCount, ExitCode            int
	OOMKilled                         bool
}

// troubled reports a container that is not running healthily: exited with
// an error, restarting, unhealthy or still starting, restarted or OOM-killed.
// A one-shot service that exited 0 is fine.
func (c previewContainer) troubled() bool {
	if c.RestartCount > 0 || c.OOMKilled || c.Health == "unhealthy" || c.Health == "starting" {
		return true
	}
	if c.Status == "exited" {
		return c.ExitCode != 0
	}
	return c.Status != "running"
}

func (c previewContainer) summary() string {
	parts := []string{c.Status}
	if c.Health != "" {
		parts = append(parts, "health="+c.Health)
	}
	parts = append(parts, "restarts="+strconv.Itoa(c.RestartCount))
	if c.Status != "running" || c.ExitCode != 0 {
		parts = append(parts, "exit="+strconv.Itoa(c.ExitCode))
	}
	if c.OOMKilled {
		parts = append(parts, "oom-killed")
	}
	service := c.Service
	if service == "" {
		service = c.Name
	}
	return fmt.Sprintf("%s (%s): %s", service, c.Name, strings.Join(parts, ", "))
}

// parsePreviewContainers reads `docker inspect` JSON, troubled containers
// first, then by service and name.
func parsePreviewContainers(raw string) ([]previewContainer, error) {
	var inspected []struct {
		ID           string `json:"Id"`
		Name         string `json:"Name"`
		RestartCount int    `json:"RestartCount"`
		State        struct {
			Status    string `json:"Status"`
			ExitCode  int    `json:"ExitCode"`
			OOMKilled bool   `json:"OOMKilled"`
			Health    *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal([]byte(raw), &inspected); err != nil {
		return nil, err
	}
	containers := make([]previewContainer, 0, len(inspected))
	for _, item := range inspected {
		c := previewContainer{
			ID: item.ID, Name: strings.TrimPrefix(item.Name, "/"), Service: item.Config.Labels["com.docker.compose.service"],
			Status: item.State.Status, RestartCount: item.RestartCount, ExitCode: item.State.ExitCode, OOMKilled: item.State.OOMKilled,
		}
		if item.State.Health != nil {
			c.Health = item.State.Health.Status
		}
		containers = append(containers, c)
	}
	slices.SortStableFunc(containers, func(a, b previewContainer) int {
		if a.troubled() != b.troubled() {
			if a.troubled() {
				return -1
			}
			return 1
		}
		if a.Service != b.Service {
			return strings.Compare(a.Service, b.Service)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return containers, nil
}

// previewLogSection is one container's log tail in a report.
type previewLogSection struct {
	Header string
	Body   string
	Weight int
}

// previewContainerReport is the status of every container of the project
// followed by each container's own log tail, troubled containers first and
// with a larger share, within limit bytes. Logs are cut per container, so a
// chatty healthy database cannot push the failing app's lines out.
func previewContainerReport(ctx context.Context, project string, limit int) string {
	ids, err := previewDockerStdout(ctx, nil, "ps", "-aq", "--filter", "label=com.docker.compose.project="+project)
	if err != nil {
		return "docker ps: " + err.Error()
	}
	if len(strings.Fields(ids)) == 0 {
		return ""
	}
	raw, err := previewDockerStdout(ctx, nil, append([]string{"inspect"}, strings.Fields(ids)...)...)
	if err != nil {
		return "docker inspect: " + err.Error()
	}
	containers, err := parsePreviewContainers(raw)
	if err != nil {
		return "parse docker inspect: " + err.Error()
	}
	sections := make([]previewLogSection, 0, len(containers))
	for _, c := range containers {
		tail, weight := previewLogsTailHealthy, 1
		if c.troubled() {
			tail, weight = previewLogsTailTroubled, previewTroubledWeight
		}
		// docker logs, not compose logs: no compose file or interpolation
		// is needed, and each container is read on its own.
		logs, _ := previewDocker(ctx, nil, "logs", "--tail", tail, c.ID)
		sections = append(sections, previewLogSection{Header: "=== " + c.summary() + " ===", Body: strings.TrimSpace(logs), Weight: weight})
	}
	return previewLogReport(containers, sections, limit)
}

// previewLogReport lays out the status block and the log sections within
// limit: the status block first (cut only when it alone exceeds limit), then
// each section's log tail from a budget shared by weight. A section shorter
// than its share gives the rest back to the others.
func previewLogReport(containers []previewContainer, sections []previewLogSection, limit int) string {
	var status strings.Builder
	status.WriteString("--- containers ---")
	for _, c := range containers {
		status.WriteString("\n" + c.summary())
	}
	out := status.String()
	if len(out) >= limit {
		return out[:limit]
	}
	budget := limit - len(out)
	for _, s := range sections {
		budget -= len(s.Header) + 2 // "\n" before the header and before the body
	}
	shares := previewLogShares(sections, max(budget, 0))
	var b strings.Builder
	b.WriteString(out)
	for i, s := range sections {
		if b.Len()+1+len(s.Header) > limit {
			break
		}
		b.WriteString("\n" + s.Header)
		if body := previewTailLines(s.Body, shares[i]); body != "" {
			b.WriteString("\n" + body)
		}
	}
	return b.String()
}

// previewLogShares splits budget bytes over the sections' bodies by weight,
// water-filling: bodies that fit in their share are kept whole and their
// unused share goes to the rest.
func previewLogShares(sections []previewLogSection, budget int) []int {
	shares := make([]int, len(sections))
	pending := map[int]bool{}
	for i, s := range sections {
		if s.Body != "" && s.Weight > 0 {
			pending[i] = true
		}
	}
	for len(pending) > 0 {
		weights := 0
		for i := range pending {
			weights += sections[i].Weight
		}
		var fit []int
		for i := range pending {
			if len(sections[i].Body)+1 <= budget*sections[i].Weight/weights {
				fit = append(fit, i)
			}
		}
		for _, i := range fit {
			shares[i] = len(sections[i].Body)
			budget -= len(sections[i].Body) + 1
			delete(pending, i)
		}
		if len(fit) == 0 {
			for i := range pending {
				shares[i] = max(budget*sections[i].Weight/weights-1, 0)
			}
			break
		}
	}
	return shares
}

// previewTailLines is the last limit bytes of value, starting at a line
// boundary when the cut falls inside a line.
func previewTailLines(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	if limit <= 0 {
		return ""
	}
	tail := value[len(value)-limit:]
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
		tail = tail[i+1:]
	}
	return tail
}
