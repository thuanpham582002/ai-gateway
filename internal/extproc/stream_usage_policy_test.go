package extproc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/envoyproxy/ai-gateway/internal/filterapi"
)

func TestStreamUsagePolicyForModel(t *testing.T) {
	policy := `{"enabled":true}`
	backend := func(model, value string) *filterapi.RuntimeBackend {
		return &filterapi.RuntimeBackend{Backend: &filterapi.Backend{
			ModelNameOverride: model,
			HeaderMutation: &filterapi.HTTPHeaderMutation{Set: []filterapi.HTTPHeader{{
				Name: streamUsagePolicyHeader, Value: value,
			}}},
		}}
	}
	config := &filterapi.RuntimeConfig{Backends: map[string]*filterapi.RuntimeBackend{
		"alias": backend("qwen", policy), "direct": backend("qwen", policy),
	}}
	got, err := streamUsagePolicyForModel(config, "qwen")
	if err != nil || got != policy {
		t.Fatalf("policy=%q err=%v", got, err)
	}
}

func TestStreamUsagePolicyForModelRejectsConflict(t *testing.T) {
	backend := func(value string) *filterapi.RuntimeBackend {
		return &filterapi.RuntimeBackend{Backend: &filterapi.Backend{
			ModelNameOverride: "qwen",
			HeaderMutation:    &filterapi.HTTPHeaderMutation{Set: []filterapi.HTTPHeader{{Name: streamUsagePolicyHeader, Value: value}}},
		}}
	}
	config := &filterapi.RuntimeConfig{Backends: map[string]*filterapi.RuntimeBackend{
		"a": backend(`{"enabled":true}`), "b": backend(`{"enabled":false}`),
	}}
	if _, err := streamUsagePolicyForModel(config, "qwen"); err == nil {
		t.Fatal("expected conflicting policies to be rejected")
	}
}

func TestNormalizeStreamUsage(t *testing.T) {
	tests := []struct {
		name    string
		policy  string
		body    string
		changed bool
		want    any
	}{
		{name: "enabled injects", policy: `{"enabled":true}`, body: `{"stream":true}`, changed: true, want: true},
		{name: "enabled overrides false", policy: `{"enabled":true}`, body: `{"stream":true,"stream_options":{"include_usage":false}}`, changed: true, want: true},
		{name: "enabled preserves true", policy: `{"enabled":true}`, body: `{"stream":true,"stream_options":{"include_usage":true}}`, changed: false, want: true},
		{name: "disabled preserves client", policy: `{"enabled":false}`, body: `{"stream":true,"stream_options":{"include_usage":false}}`, changed: false, want: false},
		{name: "non streaming unchanged", policy: `{"enabled":true}`, body: `{"stream":false}`, changed: false, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed, err := normalizeStreamUsage(tt.policy, []byte(tt.body))
			if err != nil || changed != tt.changed {
				t.Fatalf("changed=%v err=%v body=%s", changed, err, got)
			}
			var decoded map[string]any
			if err := json.Unmarshal(got, &decoded); err != nil {
				t.Fatal(err)
			}
			var include any
			if options, ok := decoded["stream_options"].(map[string]any); ok {
				include = options["include_usage"]
			}
			if include != tt.want {
				t.Fatalf("include_usage=%v want=%v body=%s", include, tt.want, got)
			}
		})
	}
}

// TestNormalizeStreamUsageDuplicateAndExtraStreamOptions covers the upstream v1.2.0
// stream_options hardening: the forwarded body must carry exactly one stream_options key,
// matching the last-wins semantics of json.Unmarshal, and keep extra fields such as vLLM's
// continuous_usage_stats.
func TestNormalizeStreamUsageDuplicateAndExtraStreamOptions(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "duplicate stream_options collapse to the last one",
			body: `{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true},"stream_options":{"include_usage":false}}`,
			want: `{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name: "extra stream_options fields are preserved",
			body: `{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":false,"continuous_usage_stats":true}}`,
			want: `{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true,"continuous_usage_stats":true}}`,
		},
		{
			name: "duplicate stream_options keep the last fields",
			body: `{"model":"gpt-4o","stream":true,"stream_options":{"continuous_usage_stats":true},"stream_options":{"include_usage":false,"continuous_usage_stats":false}}`,
			want: `{"model":"gpt-4o","stream":true,"stream_options":{"include_usage":true,"continuous_usage_stats":false}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed, err := normalizeStreamUsage(`{"enabled":true}`, []byte(tt.body))
			if err != nil || !changed {
				t.Fatalf("changed=%v err=%v body=%s", changed, err, got)
			}
			if n := strings.Count(string(got), "stream_options"); n != 1 {
				t.Fatalf("stream_options occurrences=%d body=%s", n, got)
			}
			var gotMap, wantMap map[string]any
			if err := json.Unmarshal(got, &gotMap); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tt.want), &wantMap); err != nil {
				t.Fatal(err)
			}
			gotJSON, _ := json.Marshal(gotMap)
			wantJSON, _ := json.Marshal(wantMap)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("got=%s want=%s", gotJSON, wantJSON)
			}
		})
	}
}
