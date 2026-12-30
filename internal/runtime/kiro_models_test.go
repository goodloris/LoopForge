package runtime

import (
	"reflect"
	"testing"
)

func TestParseKiroModels(t *testing.T) {
	out := []byte(`{"models":[{"model_name":"auto","model_id":"auto","rate_multiplier":1.0},{"model_id":"claude-opus-5.5","rate_multiplier":2.0},{"model_id":"gpt-5.6-terra","rate_multiplier":2.2},{"model_id":"auto"},{"model_id":"bad id"},{"model_id":""}]}`)
	got, err := parseKiroModels(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []KiroModel{{"auto", "Auto", 1}, {"claude-opus-5.5", "Claude Opus 5.5", 2}, {"gpt-5.6-terra", "GPT 5.6 Terra", 2.2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if _, err := parseKiroModels([]byte(`{"models":[]}`)); err == nil {
		t.Fatal("empty listing accepted")
	}
	if _, err := parseKiroModels([]byte("Not logged in.")); err == nil {
		t.Fatal("non-JSON accepted")
	}
}
