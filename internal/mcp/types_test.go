package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestServerToolEnabledForPromptSerializesExplicitBoolean(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		want    string
	}{
		{name: "enabled", enabled: true, want: `"enabledForPrompt":true`},
		{name: "disabled", enabled: false, want: `"enabledForPrompt":false`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(ServerRuntime{
				Name:   "fs",
				Status: "connected",
				Tools:  []ServerTool{{Name: "read", EnabledForPrompt: tc.enabled}},
			})
			if err != nil {
				t.Fatalf("marshal failed: %v", err)
			}
			if !strings.Contains(string(data), tc.want) {
				t.Fatalf("serialized runtime missing %s: %s", tc.want, data)
			}
		})
	}
}
