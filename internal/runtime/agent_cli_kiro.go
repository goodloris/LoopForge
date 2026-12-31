package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var kiroServerIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// kiroStream: `kiro-cli chat --v3 --output-format stream-json` wraps ACP
// session/update notifications ({"type":"sessionUpdate","data":{"sessionId",
// "update"}}) between runStarted and runFinished / runError.
// Kiro reports subscription credits, not tokens (TokenUsage.Credits).
type kiroStream struct {
	started  bool
	segment  int
	text     strings.Builder
	thinking strings.Builder
	failure  string
	// credits is this invocation's, sessionCredits the session total.
	credits, sessionCredits float64
}

func (k *kiroStream) flush(s *ClaudeStream) []string {
	var out []string
	if text := k.thinking.String(); text != "" {
		k.thinking.Reset()
		out = append(out, s.Thinking(text)...)
	}
	if text := k.text.String(); text != "" {
		k.text.Reset()
		out = append(out, s.Text(text)...)
	}
	k.segment++
	return out
}

// kiroToolName names an ACP tool call: MCP tools as mcp__<server>__<tool>
// from their "@server/tool" title, built-in tools by the tool ID Kiro puts
// ahead of the model's call ID (run_command_toolu_…).
func kiroToolName(update map[string]any) string {
	meta, _ := update["_meta"].(map[string]any)
	kiro, _ := meta["kiro"].(map[string]any)
	title := stringValue(update["title"])
	if server := stringValue(kiro["serverName"]); server != "" {
		tool := title
		if _, rest, ok := strings.Cut(title, "/"); ok {
			tool = rest
		}
		return "mcp__" + server + "__" + tool
	}
	if prefix, _, ok := strings.Cut(stringValue(update["toolCallId"]), "_toolu_"); ok && prefix != "" {
		return prefix
	}
	return title
}

// kiroToolCall names a call the way the Claude-style pipeline reads it: a
// sub-agent dispatch becomes Task (subagent_type, prompt), a skill load
// becomes Skill, and Kiro's schema-loading meta tools are dropped ("").
func kiroToolCall(update map[string]any) (string, any) {
	input := update["rawInput"]
	raw, _ := input.(map[string]any)
	resource := stringValue(raw["id"])
	switch name := kiroToolName(update); {
	case name == "invoke_subagent":
		return "Task", map[string]any{"subagent_type": stringValue(raw["name"]), "prompt": stringValue(raw["prompt"])}
	case strings.HasPrefix(resource, "skill::"):
		return "Skill", map[string]any{"skill": strings.TrimPrefix(resource, "skill::")}
	case strings.HasPrefix(resource, "tool::") || name == "Tool Load" || name == "Load Resource":
		return "", nil
	default:
		return name, input
	}
}

// kiroToolOutput joins the text of ACP tool call content
// ([{"type":"content","content":{"type":"text","text"}}]).
func kiroToolOutput(update map[string]any) string {
	var parts []string
	for _, item := range sliceValue(update["content"]) {
		entry, _ := item.(map[string]any)
		if inner, ok := entry["content"].(map[string]any); ok {
			parts = append(parts, contentText([]any{inner}))
		}
	}
	if len(parts) == 0 && update["rawOutput"] != nil {
		return jsonText(update["rawOutput"])
	}
	return strings.Join(parts, "\n")
}

func (k *kiroStream) translate(s *ClaudeStream, raw map[string]any) []string {
	data, _ := raw["data"].(map[string]any)
	var out []string
	if session := stringValue(data["sessionId"]); session != "" && !k.started {
		k.started = true
		out = s.Init(session, "")
	}
	switch stringValue(raw["type"]) {
	case "sessionUpdate":
		update, _ := data["update"].(map[string]any)
		switch stringValue(update["sessionUpdate"]) {
		case "agent_thought_chunk":
			content, _ := update["content"].(map[string]any)
			text := stringValue(content["text"])
			k.thinking.WriteString(text)
			out = append(out, s.Delta(fmt.Sprintf("thinking#%d", k.segment), "thinking", text)...)
		case "agent_message_chunk":
			content, _ := update["content"].(map[string]any)
			text := stringValue(content["text"])
			if k.thinking.Len() > 0 {
				// Reasoning ends where the answer starts.
				thought := k.thinking.String()
				k.thinking.Reset()
				out = append(out, s.Thinking(thought)...)
				k.segment++
			}
			k.text.WriteString(text)
			out = append(out, s.Delta(fmt.Sprintf("text#%d", k.segment), "text", text)...)
		case "tool_call", "tool_call_update":
			out = append(out, k.flush(s)...)
			id := stringValue(update["toolCallId"])
			name, input := kiroToolCall(update)
			if name == "" {
				// Tool and resource loading only discloses schemas.
				break
			}
			out = append(out, s.ToolUse(id, name, input)...)
			switch status := stringValue(update["status"]); status {
			case "completed", "failed":
				out = append(out, s.ToolResult(id, status == "failed", kiroToolOutput(update))...)
			}
		case "session_info_update":
			meta, _ := update["_meta"].(map[string]any)
			kiro, _ := meta["kiro"].(map[string]any)
			if display, ok := kiro["displayError"].(map[string]any); ok {
				k.failure = stringValue(display["message"])
			}
			// usage.credits is the session total (session_usage), which the
			// engine's per-session cursor turns into each SOP invocation's
			// share; usage.turn_credits is this invocation's, which chat
			// turns add up (promptTurnSummaries).
			switch stringValue(kiro["kind"]) {
			case "turn_completion":
				for _, item := range sliceValue(kiro["promptTurnSummaries"]) {
					entry, _ := item.(map[string]any)
					if stringValue(entry["unit"]) == "credit" {
						k.credits += float64Value(entry["usage"])
					}
				}
			case "session_usage":
				k.sessionCredits = 0
				for _, item := range sliceValue(kiro["credits"]) {
					entry, _ := item.(map[string]any)
					if stringValue(entry["unit"]) == "credit" {
						k.sessionCredits += float64Value(entry["usage"])
					}
				}
			}
			session := k.sessionCredits
			if session < k.credits {
				session = k.credits
			}
			s.SetCredits(session)
			s.SetTurnCredits(k.credits)
		}
	case "runFinished":
		out = append(out, k.flush(s)...)
		// A success with stopReason max_turn_requests ran out of its
		// per-prompt request budget mid-task; the protocol adapter reads
		// stop_reason and reports ErrMaxTurns.
		s.SetStopReason(stringValue(data["stopReason"]))
		failed := stringValue(data["status"]) != "success"
		text := stringValue(data["finalText"])
		if failed && text == "" {
			text = k.failure
			if text == "" {
				text = "Kiro CLI 运行未成功：" + stringValue(data["stopReason"])
			}
		}
		out = append(out, s.Result(text, failed)...)
	case "runError":
		out = append(out, k.flush(s)...)
		text := stringValue(data["message"])
		if text == "" {
			text = k.failure
		}
		out = append(out, s.Result(text, true)...)
	}
	return out
}

// applyKiroLogin runs Kiro CLI on a subscription login (`kiro-cli login`).
// KIRO_HOME moves ~/.kiro (MCP, steering, agents, hooks, sessions) into the
// private HOME. Without a sandbox HOME stays the machine's own, so Kiro uses
// and refreshes the login in its data directory. In any sandbox, and on a
// platform that only mounts the login (AGENTFLOW_KIRO_DATA_DIR), Kiro runs on
// a copy of just the login (copyKiroLogin) with HOME the private HOME, so no
// sandboxed agent can read the machine's conversations or write its login.
// KIRO_HOME is undocumented; it was verified against kiro-cli 3.3.0, 3.4.0 and 3.14.0.
func applyKiroLogin(options AgentCLIOptions, home AgentCLIHome, homeEnv string, argv []string, apiKeys ...string) ([]string, map[string]string, error) {
	env := map[string]string{"KIRO_HOME": homeEnv + "/.kiro", "KIRO_NO_AUTO_UPDATE": "1"}
	apiKey := ""
	if len(apiKeys) > 0 {
		apiKey = strings.TrimSpace(apiKeys[0])
	}
	// Tool search hides MCP tool schemas behind tool_load once they pass a
	// size threshold, and a model then sometimes reports a platform tool
	// such as submit_assistant_reply as unavailable. Rewritten every run,
	// so a workspace turn cannot change it. Sandboxes and the platform
	// container run as root; the root warning kiro-cli prints for that would
	// otherwise prefix every error the platform reports.
	if err := writeAgentCLIFile(home, ".kiro/settings/cli.json", []byte(`{"toolSearch.enabled":false,"app.warnOnElevatedPrivileges":false}`)); err != nil {
		return nil, nil, err
	}
	if err := writeKiroReadRoots(home, options.ReadRoots); err != nil {
		return nil, nil, err
	}
	if err := writeKiroClarifyAgent(home, options.KiroAgentTools); err != nil {
		return nil, nil, err
	}
	// API Key mode (ksk_ pool lease): isolated HOME with KIRO_API_KEY in child env only.
	// Stored login would override KIRO_API_KEY, so never copy a login DB here and skip
	// the OAuth token-refresh --list-models warmup.
	if apiKey != "" {
		keyHome := homeEnv
		if !options.Docker && !options.Sandboxed {
			keyHome = filepath.Join(home.Path(), ".loopool-keypool-home")
		}
		fsHome := filepath.FromSlash(keyHome)
		if machine, err := os.UserHomeDir(); err != nil || filepath.Clean(fsHome) == filepath.Clean(machine) {
			return nil, nil, fmt.Errorf("kiro API Key mode requires a private HOME")
		}
		kHome := HostAgentCLIHome(fsHome)
		if err := os.MkdirAll(filepath.Join(fsHome, ".local", "share"), 0o700); err != nil {
			return nil, nil, err
		}
		for _, rel := range []string{"Library/Application Support/kiro-cli/data.sqlite3", ".local/share/kiro-cli/data.sqlite3"} {
			_ = os.Remove(filepath.Join(fsHome, rel))
		}
		if err := writeAgentCLIFile(kHome, ".kiro/settings/cli.json", []byte(`{"toolSearch.enabled":false,"app.warnOnElevatedPrivileges":false}`)); err != nil {
			return nil, nil, err
		}
		if err := writeKiroReadRoots(kHome, options.ReadRoots); err != nil {
			return nil, nil, err
		}
		if err := writeKiroClarifyAgent(kHome, options.KiroAgentTools); err != nil {
			return nil, nil, err
		}
		keyEnv := map[string]string{
			"KIRO_HOME":           keyHome + "/.kiro",
			"KIRO_NO_AUTO_UPDATE": "1",
			"KIRO_API_KEY":        apiKey,
			"HOME":                keyHome,
			"XDG_DATA_HOME":       keyHome + "/.local/share",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if options.Docker {
			keyEnv["AGENTFLOW_KIRO_RUNTIME"] = "/workspace/.agentflow/kiro-runtime"
			if strings.TrimSpace(os.Getenv("AGENTFLOW_ISOLATED_IMAGE")) == "" && RuntimeCLIDir() != "" {
				if cached, err := EnsureKiroCLICache(ctx); err == nil {
					keyEnv["AGENTFLOW_KIRO_CLI"] = cached
				}
			}
		} else if runtimeDir, err := ensureKiroHostRuntime(ctx); err == nil {
			keyEnv["AGENTFLOW_KIRO_RUNTIME"] = runtimeDir
		}
		return kiroWrapperArgv(options, false), keyEnv, nil
	}
	if !options.Sandboxed && !options.Docker && strings.TrimSpace(os.Getenv(kiroDataDirEnv)) == "" {
		if machine, err := os.UserHomeDir(); err == nil && machine != "" {
			env["HOME"] = machine
		}
		return argv, env, nil
	}
	rel := kiroCopyDataRel
	if !options.Docker {
		// A process sandbox runs this machine's kiro-cli, which looks for
		// its database where this OS keeps it.
		rel = kiroHostDataRel()
		env["XDG_DATA_HOME"] = homeEnv + "/.local/share"
	}
	if err := copyKiroLogin(home, rel); err != nil {
		return nil, nil, err
	}
	env["HOME"] = homeEnv
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if options.Docker {
		// The runtime unpacks once per run into the workspace, unless the
		// image ships one in KIRO_RUNTIME_DIR.
		// ponytail: about 20 s per run, because a shared writable cache
		// would let one run's agent alter another's runtime.
		env["AGENTFLOW_KIRO_RUNTIME"] = "/workspace/.agentflow/kiro-runtime"
		// An image without kiro-cli (a custom Dockerfile, or a sandbox an
		// execution machine builds) runs the machine's cached copy from the
		// read-only RuntimeCLIDir mount; without one it installs the pinned
		// release into the private HOME.
		if strings.TrimSpace(os.Getenv("AGENTFLOW_ISOLATED_IMAGE")) == "" && RuntimeCLIDir() != "" {
			if cached, err := EnsureKiroCLICache(ctx); err == nil {
				env["AGENTFLOW_KIRO_CLI"] = cached
			} else {
				log.Printf("kiro-cli cache unavailable, sandbox installs its own: %v", err)
			}
		}
	} else if runtimeDir, err := ensureKiroHostRuntime(ctx); err == nil {
		// Read-only use of a runtime this machine unpacked once.
		env["AGENTFLOW_KIRO_RUNTIME"] = runtimeDir
	} else {
		log.Printf("kiro-cli runtime cache unavailable, the private HOME unpacks its own: %v", err)
	}
	// A copy refreshes its own token; an expired one can fail the first
	// prompt of a fresh database, so a model listing refreshes it first.
	// Session leases name the PID and host of the container that wrote them,
	// which a later container cannot check, so they would refuse --resume-id.
	// ponytail: removing them assumes the platform never runs two turns of
	// one Kiro session at once, which its per-session queue guarantees.
	// Nothing under HOME goes before the trusted PATH and system tools run
	// by absolute path: a conversation keeps its HOME across turns, and an
	// executable a workspace turn planted there must not run in a later
	// platform-mode turn. Only a Docker sandbox, which has no trusted copy
	// to shadow, falls back to installing kiro-cli into HOME.
	return kiroWrapperArgv(options, true, argv...), env, nil
}

func kiroWrapperArgv(options AgentCLIOptions, warmup bool, argv ...string) []string {
	install := `command -v "$1" >/dev/null 2>&1 || { echo "kiro-cli 未安装" >&2; exit 127; }`
	if options.Docker {
		install = `command -v "$1" >/dev/null 2>&1 || PATH="$PATH:$HOME/.local/bin"
command -v "$1" >/dev/null 2>&1 || {
` + kiroInstallScript(`"$HOME/.local/bin"`) + `
} >&2 || exit 1`
	}
	warmupLine := ""
	if warmup {
		warmupLine = "\"$1\" chat --list-models --format json >/dev/null 2>&1\n"
	}
	script := `if [ -z "${KIRO_RUNTIME_DIR:-}" ] && [ -n "${AGENTFLOW_KIRO_RUNTIME:-}" ]; then KIRO_RUNTIME_DIR=$AGENTFLOW_KIRO_RUNTIME; export KIRO_RUNTIME_DIR; fi
if ! command -v "$1" >/dev/null 2>&1 && [ -x "${AGENTFLOW_KIRO_CLI:-}" ]; then PATH="${AGENTFLOW_KIRO_CLI%/*}:$PATH"; fi
` + install + `
export PATH
/bin/rm -f "$KIRO_HOME"/session-leases/*.lease 2>/dev/null
` + warmupLine + `exec "$@"`
	cmd := append([]string{"sh", "-c", script, "kiro"}, argv...)
	return cmd
}

// kiroConversationKeep is what a conversation's KIRO_HOME keeps between
// turns: native sessions and login state, plus what the platform rewrites
// before every turn (MCP settings, role agents, skills).
var kiroConversationKeep = map[string]bool{
	"sessions": true, "session-index": true, "session-leases": true, "logs": true,
	"identities": true, "cloud-cache": true, "enterprise-management": true,
	"agents": true, "skills": true, "settings": true,
}

// resetKiroConversationHome removes everything else from KIRO_HOME, the
// MCP settings file aside: a workspace turn can write the home, and hooks,
// permission rules, steering or Powers it planted there would otherwise load
// in a later platform-mode turn. Kiro reads hooks from every file in
// KIRO_HOME/hooks, so guarding one file would not be enough.
func resetKiroConversationHome(home AgentCLIHome) error {
	root, err := openAgentCLIHome(home)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(".kiro", 0o700); err != nil {
		return err
	}
	clear := func(dir string, keep func(string) bool) error {
		f, err := root.Open(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return err
		}
		for _, name := range names {
			if !keep(name) {
				if err := root.RemoveAll(dir + "/" + name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := clear(".kiro", func(name string) bool { return kiroConversationKeep[name] }); err != nil {
		return err
	}
	return clear(".kiro/settings", func(name string) bool { return name == "mcp.json" || name == "cli.json" })
}

// kiroSessionIDRe matches the native session IDs (sess_<uuid>) that name
// Kiro's lease files, so an ID never names another path.
var kiroSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// removeStaleKiroSessionLease removes the lease, and its acquisition lock,
// that a stopped workspace-mode Kiro left for session in the conversation's
// KIRO_HOME (<root>/home/.kiro) before kiro-cli on this machine resumes
// session. The Docker supervisor kills kiro-cli, which then never releases
// its lease. Kiro stamps a lease with its hostname and probes the PID only
// when that is its own, so it counts a container's lease as live until the
// file is 135 s old and refuses the resume with SessionHeldElsewhereError
// (kiro-cli 3.11.1, SessionLeases.judge).
//
// The caller holds the conversation root, so no other phase of this
// conversation runs. A lease from another host is removed only when no
// workspace supervisor left in <root>/home/tmp is still running: one whose
// stop was not confirmed may still hold the session, and then kiro-cli's own
// 135 s rule applies. A lease stamped with this host is left to kiro-cli,
// which probes its PID.
func removeStaleKiroSessionLease(root, session string) error {
	if !kiroSessionIDRe.MatchString(session) {
		return nil
	}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	dir, err := openAgentCLIHome(AgentCLIHome{Base: root, Rel: "home"})
	if err != nil {
		return err
	}
	defer dir.Close()
	if running, err := conversationSupervisorRunning(dir); err != nil || running {
		return err
	}
	for _, name := range []string{session + ".lease", session + ".lease.lock"} {
		path := ".kiro/session-leases/" + name
		data, err := readAgentCLIHomeFile(dir, path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		var stamp struct {
			V      int    `json:"v"`
			HostID string `json:"hostId"`
		}
		if json.Unmarshal(data, &stamp) != nil || stamp.V != 1 || stamp.HostID == "" || stamp.HostID == host {
			continue
		}
		if err := dir.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// conversationSupervisorRunning reports whether a Docker conversation
// supervisor (dockerConversationProcessSupervisor) left a state file in
// home/tmp that is not done. A confirmed stop deletes the file.
func conversationSupervisorRunning(home *os.Root) (bool, error) {
	f, err := home.Open("tmp")
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !strings.HasPrefix(name, "process-") || !strings.HasSuffix(name, ".pid") {
			continue
		}
		data, err := readAgentCLIHomeFile(home, "tmp/"+name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		var state struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(data, &state) != nil || state.Status != "done" {
			return true, nil
		}
	}
	return false, nil
}

// readAgentCLIHomeFile reads a small state file that a workspace turn could
// have replaced with a large one.
func readAgentCLIHomeFile(home *os.Root, path string) ([]byte, error) {
	f, err := home.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

// kiroPermissionsRel is the user-scope Kiro V3 permission policy.
const kiroPermissionsRel = ".kiro/settings/permissions.yaml"

// writeKiroReadRoots denies every file read outside roots through the
// user-scope permission policy, or removes a policy an earlier run left. A
// deny wins over --trust-tools, which otherwise trusts reads anywhere on
// disk; Kiro's own workspace-escape rule refuses symlinks that leave the
// workspace. Verified against kiro-cli 3.4.0 and 3.14.0: absolute paths outside the
// roots are refused, read, grep and glob inside them still work. The
// agent profile's toolsSettings.allowedPaths is not enforced by V3.
// ponytail: roots are glob patterns, so a root containing *?[]{} would be
// over-denied (the safe direction); the platform's clarify paths never do.
func writeKiroReadRoots(home AgentCLIHome, roots []string) error {
	var exclude []string
	for _, root := range roots {
		root = filepath.ToSlash(filepath.Clean(strings.TrimSpace(root)))
		if root == "." || !strings.HasPrefix(root, "/") || root == "/" {
			continue
		}
		exclude = append(exclude, root, root+"/**")
	}
	if len(exclude) == 0 {
		dir, err := openAgentCLIHome(home)
		if err != nil {
			return err
		}
		defer dir.Close()
		if err := dir.Remove(kiroPermissionsRel); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	// JSON is YAML, and needs no quoting rules of its own.
	data, err := json.Marshal(map[string]any{"rules": []any{map[string]any{"capability": "fs_read", "effect": "deny", "match": []string{"/**"}, "exclude": exclude}}})
	if err != nil {
		return err
	}
	return writeAgentCLIFile(home, kiroPermissionsRel, data)
}

// kiroClarifyAgent is the Kiro CLI agent requirement clarification runs as.
const kiroClarifyAgent = "loopforge-clarify"

// kiroClarifyAgentRel is where kiro-cli looks for it under KIRO_HOME.
const kiroClarifyAgentRel = ".kiro/agents/" + kiroClarifyAgent + ".json"

// writeKiroClarifyAgent writes the agent that offers the model only tools,
// or removes one an earlier run left when tools is empty. Verified against
// kiro-cli 3.4.0 and 3.14.0: with tools read, grep, glob and @server the
// model sees no shell, user-level MCP servers named there still connect,
// and permissions.yaml (writeKiroReadRoots) still applies.
func writeKiroClarifyAgent(home AgentCLIHome, tools []string) error {
	if len(tools) == 0 {
		dir, err := openAgentCLIHome(home)
		if err != nil {
			return err
		}
		defer dir.Close()
		if err := dir.Remove(kiroClarifyAgentRel); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(map[string]any{
		"name":         kiroClarifyAgent,
		"description":  "Requirement clarification: read-only file tools and the platform MCP server",
		"tools":        tools,
		"allowedTools": tools,
	})
	if err != nil {
		return err
	}
	return writeAgentCLIFile(home, kiroClarifyAgentRel, data)
}
