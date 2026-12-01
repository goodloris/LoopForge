package runtime

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// maxArgStrlen is Linux MAX_ARG_STRLEN: exec fails with E2BIG when any single
// argv string is longer.
const maxArgStrlen = 128 << 10

// A Kiro chat turn that starts a fresh native session embeds the whole
// history. Kiro takes the prompt only on argv, so the full prompt goes to a
// readable file and argv only references it.
func TestAgentCLICommandKiroMovesOversizedPromptToFile(t *testing.T) {
	prompt := strings.Repeat("历史对话内容", 600<<10/18) // ~600KB
	for _, chat := range []bool{false, true} {
		dir := t.TempDir()
		file := filepath.Join(dir, "kiro-prompt.md")
		o := AgentCLICommandOptions{Prompt: prompt, SystemPrompt: "系统指令", SystemPromptFile: filepath.Join(dir, "kiro-system.md"), LongPromptFile: file, Chat: chat}
		argv := AgentCLICommand(AgentCLIKiro, o).Argv
		referenced := false
		for _, arg := range argv {
			if len(arg) >= maxArgStrlen {
				t.Fatalf("chat=%v: argv element of %d bytes exceeds MAX_ARG_STRLEN", chat, len(arg))
			}
			referenced = referenced || strings.Contains(arg, file)
		}
		if !referenced {
			t.Fatalf("chat=%v: argv does not reference the prompt file: %q", chat, argv)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("chat=%v: %v", chat, err)
		}
		full := AgentCLICommand(AgentCLIKiro, AgentCLICommandOptions{Prompt: prompt, SystemPrompt: o.SystemPrompt, SystemPromptFile: o.SystemPromptFile, Chat: chat}).Argv
		if !slices.Contains(full, string(data)) || !strings.Contains(string(data), prompt) {
			t.Fatalf("chat=%v: the prompt file is not the complete prompt (%d bytes)", chat, len(data))
		}
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("chat=%v: prompt file mode %v, %v", chat, info.Mode().Perm(), err)
		}
	}
}

// A read-only chat turn trusts only the read tools: the reference tells Kiro
// to page the file with them instead of reaching for a shell it does not
// have. Workspace and SOP turns keep the plain wording (they have a shell).
func TestAgentCLICommandKiroReferenceWordingFollowsTools(t *testing.T) {
	prompt := strings.Repeat("历史对话内容", 600<<10/18)
	for name, o := range map[string]AgentCLICommandOptions{
		"platform":  {Chat: true},
		"workspace": {Chat: true, Workspace: true},
		"sop":       {},
	} {
		dir := t.TempDir()
		o.Prompt, o.SystemPrompt = prompt, "系统指令"
		o.SystemPromptFile, o.LongPromptFile = filepath.Join(dir, "kiro-system.md"), filepath.Join(dir, "kiro-prompt.md")
		argv := AgentCLICommand(AgentCLIKiro, o).Argv
		last := argv[len(argv)-1]
		if !strings.Contains(last, o.LongPromptFile) {
			t.Fatalf("%s: reference does not name the file: %q", name, last)
		}
		readTool := strings.Contains(last, "read 工具") && strings.Contains(last, "offset/limit") && strings.Contains(last, "不要使用 shell")
		if readTool != (name == "platform") {
			t.Fatalf("%s: read-tool wording = %v: %q", name, readTool, last)
		}
	}
}

func TestAgentCLICommandKiroKeepsShortPromptOnArgv(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "kiro-prompt.md")
	if err := os.WriteFile(file, []byte("上一轮的长提示词"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := AgentCLICommandOptions{Prompt: "短问题", SystemPrompt: "系统指令", SystemPromptFile: filepath.Join(dir, "kiro-system.md"), Resume: "s-1", Chat: true}
	want := AgentCLICommand(AgentCLIKiro, o).Argv
	o.LongPromptFile = file
	if got := AgentCLICommand(AgentCLIKiro, o).Argv; !slices.Equal(got, want) {
		t.Fatalf("short prompt changed argv:\n got %q\nwant %q", got, want)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("a stale prompt file from an earlier turn was left behind: %v", err)
	}
}

// Kiro calls without built-in tools cannot read a file outside their read
// roots, so a reference would silently drop the task; they keep the prompt
// inline and fail with the explained E2BIG instead.
func TestAgentCLICommandKiroMCPOnlyKeepsPromptInline(t *testing.T) {
	prompt := strings.Repeat("x", maxArgvPromptBytes+1)
	file := filepath.Join(t.TempDir(), "kiro-prompt.md")
	argv := AgentCLICommand(AgentCLIKiro, AgentCLICommandOptions{Prompt: prompt, LongPromptFile: file, Chat: true, MCPOnly: true}).Argv
	if argv[len(argv)-1] != prompt {
		t.Fatal("an MCP-only Kiro call was pointed at a file it cannot read")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("prompt file written for an MCP-only Kiro call: %v", err)
	}
}

// LongPromptFile is Kiro-only: every other CLI builds exactly the argv it
// builds without it and leaves no file behind.
func TestAgentCLICommandLongPromptFileIgnoredByOtherCLIs(t *testing.T) {
	long := strings.Repeat("历史对话内容", 600<<10/18)
	for _, kind := range AgentCLIKinds {
		if kind == AgentCLIKiro {
			continue
		}
		for _, prompt := range []string{"短问题", long} {
			for _, chat := range []bool{false, true} {
				dir := t.TempDir()
				file := filepath.Join(dir, kind+"-prompt.md")
				// Resume pins Pi's otherwise random --session-id.
				o := AgentCLICommandOptions{Model: "m", Prompt: prompt, SystemPrompt: "系统指令", SystemPromptFile: filepath.Join(dir, kind+"-system.md"), Resume: "s-1", Chat: chat}
				want := AgentCLICommand(kind, o)
				o.LongPromptFile = file
				got := AgentCLICommand(kind, o)
				if !slices.Equal(got.Argv, want.Argv) || got.AgentCLI.SystemPromptFile != want.AgentCLI.SystemPromptFile {
					t.Fatalf("%s chat=%v len=%d: LongPromptFile changed the command", kind, chat, len(prompt))
				}
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatalf("%s chat=%v: LongPromptFile was written: %v", kind, chat, err)
				}
			}
		}
	}
}
