package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const ProjectCredentialEnvLimit = 64 * 1024

const (
	ProjectCredentialPassword = "username-password"
	ProjectCredentialToken    = "token"
	ProjectCredentialAKSK     = "aksk"
	ProjectCredentialCustom   = "custom"
	// ProjectCredentialEnvFile is a whole dotenv file: any number of
	// variables, limited only by ProjectCredentialEnvLimit.
	ProjectCredentialEnvFile = "env-file"
)

// PreviewPlatformVariables are set by the platform in every compose
// preview; a credential cannot supply them.
var PreviewPlatformVariables = []string{"LF_PREVIEW_ID"}

// ProjectCredentialAccessNotesLimit caps a credential's access notes (runes).
const ProjectCredentialAccessNotesLimit = 2000

// ProjectCredential contains only information safe to return to project members.
type ProjectCredential struct {
	ID        string   `json:"id"`
	ProjectID string   `json:"projectId"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Variables []string `json:"variables"`
	// VisibleVariables are the variables whose values project readers see
	// on the demo environment cards the credential is injected into; all
	// others stay write-only. AccessNotes is the project's own text for
	// those cards and may reference visible variables as {{NAME}}.
	VisibleVariables []string  `json:"visibleVariables"`
	AccessNotes      string    `json:"accessNotes,omitempty"`
	Disabled         bool      `json:"disabled"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type ProjectCredentialInput struct {
	Name     string                           `json:"name"`
	Kind     string                           `json:"kind"`
	Fields   []ProjectCredentialVariableInput `json:"fields"`
	Disabled bool                             `json:"disabled"`
	// VisibleVariables and AccessNotes: see ProjectCredential. Names refer
	// to the saved (new) variable names.
	VisibleVariables []string `json:"visibleVariables,omitempty"`
	AccessNotes      string   `json:"accessNotes,omitempty"`
	// Dotenv replaces Fields with the parsed variables of an env-file
	// credential (create, or overwrite every value).
	Dotenv string `json:"dotenv,omitempty"`
}

type ProjectCredentialVariableInput struct {
	Name         string  `json:"name"`
	PreviousName string  `json:"previousName,omitempty"`
	Value        *string `json:"value,omitempty"`
}

var projectCredentialVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

var projectCredentialReservedNames = []string{
	"HOME", "USERPROFILE", "PATH", "PWD", "OLDPWD", "SHELL", "TMPDIR", "TMP", "TEMP", "IFS", "ENV", "BASH_ENV", "ZDOTDIR",
	"PYTHONPATH", "PYTHONHOME", "NODE_OPTIONS", "RUBYOPT", "PERL5OPT", "JAVA_TOOL_OPTIONS",
	"GITHUB_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN", "GLAB_TOKEN", "TEA_TOKEN", "CNB_TOKEN",
	"GIT_ASKPASS", "GIT_EXEC_PATH", "GIT_PROXY_COMMAND", "SSH_ASKPASS", "SSH_AUTH_SOCK",
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_GEMINI_BASE_URL",
	"MOONSHOT_API_KEY", "DSH_HOME", "PI_CODING_AGENT_DIR",
}

var projectCredentialReservedPrefixes = []string{
	"AGENTFLOW_", "LOOPFORGE_", "LD_", "DYLD_", "GIT_CONFIG", "GIT_SSH", "GH_", "OTEL_",
	"AGY_", "ANTHROPIC_", "CLAUDE_", "CODEBUDDY_", "CODEX_", "CURSOR_", "DEEPSEEK_",
	"GEMINI_", "KIMI_", "KIRO_", "OPENAI_", "OPENCODE_", "ZCODE_",
}

func ValidateProjectCredentialVariable(name string) error {
	if !projectCredentialVariableName.MatchString(name) {
		return fmt.Errorf("环境变量名无效")
	}
	// Credential names must also be safe on case-insensitive execution hosts.
	key := strings.ToUpper(name)
	if slices.Contains(projectCredentialReservedNames, key) {
		return fmt.Errorf("环境变量名 %s 由沙箱保留", name)
	}
	for _, prefix := range projectCredentialReservedPrefixes {
		if strings.HasPrefix(key, prefix) {
			return fmt.Errorf("环境变量名 %s 由沙箱保留", name)
		}
	}
	return nil
}

// ValidatePreviewCredentialVariable checks a variable injected into a compose
// preview: only the name syntax and the platform's own preview variables.
// Sandbox reserved names stay usable in preview containers.
func ValidatePreviewCredentialVariable(name string) error {
	if !projectCredentialVariableName.MatchString(name) {
		return fmt.Errorf("环境变量名 %s 无效", name)
	}
	key := strings.ToUpper(name)
	for _, reserved := range PreviewPlatformVariables {
		if key == reserved {
			return fmt.Errorf("环境变量名 %s 由演示环境保留", name)
		}
	}
	return nil
}

// WithDotenv parses Dotenv into Fields for an env-file credential. Without
// Dotenv the input is returned unchanged.
func (v ProjectCredentialInput) WithDotenv() (ProjectCredentialInput, error) {
	if strings.TrimSpace(v.Dotenv) == "" {
		v.Dotenv = ""
		return v, nil
	}
	if v.Kind != ProjectCredentialEnvFile {
		return v, fmt.Errorf("只有环境变量文件类型可以粘贴 dotenv 内容")
	}
	values, err := ParseDotenv(v.Dotenv)
	if err != nil {
		return v, err
	}
	fields := make([]ProjectCredentialVariableInput, 0, len(values))
	for _, kv := range values {
		value := kv[1]
		fields = append(fields, ProjectCredentialVariableInput{Name: kv[0], Value: &value})
	}
	v.Fields, v.Dotenv = fields, ""
	return v, nil
}

// ParseDotenv parses a dotenv file into ordered name/value pairs. It accepts
// the subset of the Compose dotenv syntax that needs no variable
// substitution: KEY=VALUE lines, blank lines and # comments, an optional
// "export " prefix, unquoted values with trailing " #" comments, single
// quoted values taken literally and double quoted values with \" and \\
// escapes. $ is always literal. Values are single line.
func ParseDotenv(text string) ([][2]string, error) {
	var out [][2]string
	seen := map[string]int{}
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		name, value, ok := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !ok || !projectCredentialVariableName.MatchString(name) {
			return nil, fmt.Errorf("第 %d 行不是有效的 KEY=VALUE", lineNo)
		}
		value = strings.TrimSpace(value)
		switch {
		case strings.HasPrefix(value, "'"):
			end := strings.Index(value[1:], "'")
			if end < 0 || strings.TrimSpace(stripDotenvComment(value[end+2:])) != "" {
				return nil, fmt.Errorf("第 %d 行的单引号值未正确结束", lineNo)
			}
			value = value[1 : end+1]
		case strings.HasPrefix(value, `"`):
			var b strings.Builder
			closed := -1
			for j := 1; j < len(value); j++ {
				c := value[j]
				if c == '\\' && j+1 < len(value) && (value[j+1] == '"' || value[j+1] == '\\') {
					b.WriteByte(value[j+1])
					j++
					continue
				}
				if c == '"' {
					closed = j
					break
				}
				b.WriteByte(c)
			}
			if closed < 0 || strings.TrimSpace(stripDotenvComment(value[closed+1:])) != "" {
				return nil, fmt.Errorf("第 %d 行的双引号值未正确结束", lineNo)
			}
			value = b.String()
		default:
			value = strings.TrimSpace(stripDotenvComment(value))
		}
		if value == "" {
			return nil, fmt.Errorf("第 %d 行 %s 的值为空", lineNo, name)
		}
		key := strings.ToUpper(name)
		if previous, dup := seen[key]; dup {
			return nil, fmt.Errorf("第 %d 行的 %s 与第 %d 行重复", lineNo, name, previous)
		}
		seen[key] = lineNo
		out = append(out, [2]string{name, value})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("dotenv 内容里没有变量")
	}
	return out, nil
}

// stripDotenvComment drops a " #" comment from an unquoted value or from
// what follows a closing quote.
func stripDotenvComment(s string) string {
	if strings.HasPrefix(s, "#") {
		return ""
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
			return s[:i]
		}
	}
	return s
}

func (v ProjectCredentialInput) Validate() error {
	name := strings.TrimSpace(v.Name)
	if count := len([]rune(name)); count < 1 || count > 80 {
		return fmt.Errorf("请输入 1 到 80 个字符的凭据名称")
	}
	count := len(v.Fields)
	switch v.Kind {
	case ProjectCredentialPassword:
		if count != 2 {
			return fmt.Errorf("账号密码需要填写账号和密码")
		}
	case ProjectCredentialToken:
		if count != 1 {
			return fmt.Errorf("API Token / API Key 需要填写一个变量")
		}
	case ProjectCredentialAKSK:
		if count != 2 && count != 3 {
			return fmt.Errorf("AK/SK 需要填写访问密钥和密钥值，可添加 Session Token")
		}
	case ProjectCredentialCustom:
		if count < 1 || count > 16 {
			return fmt.Errorf("自定义凭据需要 1 到 16 个变量")
		}
	case ProjectCredentialEnvFile:
		if count < 1 {
			return fmt.Errorf("环境变量文件至少需要一个变量")
		}
	default:
		return fmt.Errorf("请选择有效的凭据类型")
	}
	names := make(map[string]bool, count)
	validate := ValidateProjectCredentialVariable
	if v.Kind == ProjectCredentialEnvFile {
		// Sandbox reserved names are checked when the credential is bound
		// to a sandbox; a preview may set them in its own containers.
		validate = ValidatePreviewCredentialVariable
	}
	for _, field := range v.Fields {
		if err := validate(field.Name); err != nil {
			return err
		}
		key := strings.ToUpper(field.Name)
		if names[key] {
			return fmt.Errorf("环境变量 %s 重复", field.Name)
		}
		names[key] = true
	}
	fields := make(map[string]bool, count)
	for _, field := range v.Fields {
		fields[field.Name] = true
	}
	visible := make(map[string]bool, len(v.VisibleVariables))
	for _, name := range v.VisibleVariables {
		if !fields[name] {
			return fmt.Errorf("成员可见的变量 %s 不在凭据里", name)
		}
		visible[name] = true
	}
	if len([]rune(v.AccessNotes)) > ProjectCredentialAccessNotesLimit {
		return fmt.Errorf("访问说明不能超过 %d 个字符", ProjectCredentialAccessNotesLimit)
	}
	for _, segment := range ParseAccessNotes(v.AccessNotes) {
		if segment.Variable == "" {
			continue
		}
		if !fields[segment.Variable] {
			return fmt.Errorf("访问说明引用的 {{%s}} 不在凭据里", segment.Variable)
		}
		if !visible[segment.Variable] {
			return fmt.Errorf("访问说明引用的 {{%s}} 不是成员可见的变量，请先把它设为成员可见", segment.Variable)
		}
	}
	return nil
}

// AccessNoteSegment is one piece of a credential's access notes: literal
// text, or a {{NAME}} reference to a variable.
type AccessNoteSegment struct {
	Text     string
	Variable string
}

var accessNoteReference = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]{0,127})\s*\}\}`)

// ParseAccessNotes splits access notes into text and {{NAME}} references.
// Anything that is not a well-formed reference stays text.
func ParseAccessNotes(notes string) []AccessNoteSegment {
	var out []AccessNoteSegment
	rest := 0
	for _, m := range accessNoteReference.FindAllStringSubmatchIndex(notes, -1) {
		if m[0] > rest {
			out = append(out, AccessNoteSegment{Text: notes[rest:m[0]]})
		}
		out = append(out, AccessNoteSegment{Variable: notes[m[2]:m[3]]})
		rest = m[1]
	}
	if rest < len(notes) {
		out = append(out, AccessNoteSegment{Text: notes[rest:]})
	}
	return out
}

// ProjectCredentialAccess applies the credential policy even for shared or
// ownerless projects. Anonymous callers do not get access to project secrets.
func ProjectCredentialAccess(project Project, userID int64, platformAdmin bool) (use, manage bool) {
	if userID <= 0 || project.ID == "" || project.ArchivedAt != nil {
		return false, false
	}
	if platformAdmin || project.OwnerID == userID {
		return true, true
	}
	for _, member := range project.Members {
		if member.UserID == userID {
			role := strings.ToLower(strings.TrimSpace(member.Role))
			return role == "member" || role == "maintainer", role == "maintainer"
		}
	}
	return false, false
}
