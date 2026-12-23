package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseAccessNotes(t *testing.T) {
	got := ParseAccessNotes("后台 {{ USER }} / {{PASS}}，{{bad-name}} {{")
	want := []AccessNoteSegment{{Text: "后台 "}, {Variable: "USER"}, {Text: " / "}, {Variable: "PASS"}, {Text: "，{{bad-name}} {{"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("segments = %#v", got)
	}
	if ParseAccessNotes("") != nil {
		t.Fatal("empty notes have segments")
	}
}

func TestProjectCredentialAccessValidation(t *testing.T) {
	v := "x"
	base := ProjectCredentialInput{Name: "demo", Kind: ProjectCredentialCustom, Fields: []ProjectCredentialVariableInput{{Name: "USER", Value: &v}, {Name: "KEY", Value: &v}}}
	ok := base
	ok.VisibleVariables, ok.AccessNotes = []string{"USER"}, "登录 {{USER}}"
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]ProjectCredentialInput{
		"unknown visible": {VisibleVariables: []string{"NOPE"}},
		"secret ref":      {VisibleVariables: []string{"USER"}, AccessNotes: "{{KEY}}"},
		"unknown ref":     {AccessNotes: "{{NOPE}}"},
		"too long":        {AccessNotes: strings.Repeat("字", ProjectCredentialAccessNotesLimit+1)},
	} {
		bad := base
		bad.VisibleVariables, bad.AccessNotes = input.VisibleVariables, input.AccessNotes
		if err := bad.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
