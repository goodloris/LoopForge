package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseDotenv(t *testing.T) {
	got, err := ParseDotenv("# comment\n\nexport API_KEY=sk-1 # trailing\nPLAIN = a#b \nSINGLE='$HOME \"x\"'\nDOUBLE=\"q\\\"t\\\\ $X\"  # c\nURL=postgres://u:p@h/db?x=1\r\nPATH=/opt/bin\n")
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"API_KEY", "sk-1"}, {"PLAIN", "a#b"}, {"SINGLE", `$HOME "x"`}, {"DOUBLE", `q"t\ $X`}, {"URL", "postgres://u:p@h/db?x=1"}, {"PATH", "/opt/bin"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed = %q", got)
	}
	for text, line := range map[string]string{
		"A=1\nnot a pair":    "第 2 行",
		"A=1\na=2":           "与第 1 行重复",
		"A='open":            "单引号",
		"A=\"x\" junk":       "双引号",
		"1A=x":               "第 1 行",
		"A=":                 "值为空",
		"# only a comment\n": "没有变量",
	} {
		if _, err := ParseDotenv(text); err == nil || !strings.Contains(err.Error(), line) {
			t.Errorf("ParseDotenv(%q) err = %v, want %q", text, err, line)
		}
	}
}

func TestEnvFileCredentialInput(t *testing.T) {
	input, err := ProjectCredentialInput{Name: "env", Kind: ProjectCredentialEnvFile, Dotenv: "PATH=/x\nAGENTFLOW_URL=http://p\n"}.WithDotenv()
	if err != nil || len(input.Fields) != 2 || input.Dotenv != "" {
		t.Fatalf("WithDotenv = %+v %v", input, err)
	}
	// Sandbox reserved names are allowed in an env file; platform preview
	// variables are not.
	if err := input.Validate(); err != nil {
		t.Fatalf("reserved names refused: %v", err)
	}
	many := ProjectCredentialInput{Name: "many", Kind: ProjectCredentialEnvFile}
	for i := range 40 {
		v := "x"
		many.Fields = append(many.Fields, ProjectCredentialVariableInput{Name: "V" + strings.Repeat("A", i+1), Value: &v})
	}
	if err := many.Validate(); err != nil {
		t.Fatalf("40 variables refused: %v", err)
	}
	bad, _ := ProjectCredentialInput{Name: "bad", Kind: ProjectCredentialEnvFile, Dotenv: "PREVIEW_ADMIN_PASSWORD=x"}.WithDotenv()
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "演示环境保留") {
		t.Fatalf("platform variable err = %v", err)
	}
	if _, err := (ProjectCredentialInput{Name: "t", Kind: ProjectCredentialToken, Dotenv: "A=1"}).WithDotenv(); err == nil {
		t.Fatal("dotenv accepted for a token credential")
	}
	custom := ProjectCredentialInput{Name: "c", Kind: ProjectCredentialCustom, Fields: []ProjectCredentialVariableInput{{Name: "PATH"}}}
	if err := custom.Validate(); err == nil {
		t.Fatal("custom credential accepted a sandbox reserved name")
	}
}

func TestPreviewCredentialsUnsupportedReason(t *testing.T) {
	if reason := (Runner{RunnerVersion: RunnerVersionUpstreamV045Sync}).PreviewCredentialsUnsupportedReason(); !strings.Contains(reason, RunnerVersionPreviewCredentials) {
		t.Fatalf("old runner reason = %q", reason)
	}
	host := Runner{RunnerVersion: RunnerVersionPreviewCredentials, PreviewHost: &RunnerPreviewHost{}}
	if reason := host.PreviewCredentialsUnsupportedReason(); !strings.Contains(reason, "format: raw") {
		t.Fatalf("no raw reason = %q", reason)
	}
	host.PreviewHost.EnvFileRaw = true
	if reason := host.PreviewCredentialsUnsupportedReason(); reason != "" {
		t.Fatalf("capable host reason = %q", reason)
	}
	if reason := (Runner{RunnerVersion: RunnerVersionPreviewCredentials}).PreviewCredentialsUnsupportedReason(); reason != "" {
		t.Fatalf("manual host reason = %q", reason)
	}
}

// The platform's own preview variables cannot come from a credential (#129).
func TestPreviewCredentialReservesPlatformVariables(t *testing.T) {
	for _, name := range []string{"LF_PREVIEW_ID", "LF_PREVIEW_URL", "lf_preview_url", "PREVIEW_ADMIN_PASSWORD"} {
		if err := ValidatePreviewCredentialVariable(name); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if err := ValidatePreviewCredentialVariable("STARTER_PUBLIC_URL"); err != nil {
		t.Fatal(err)
	}
}
