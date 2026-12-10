package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCustomReasoningEffortMappingSources(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformComposite, PlatformAnthropic} {
		t.Run(platform, func(t *testing.T) {
			for _, source := range []string{"hight", "ultra", "custom-level_1", "自定义", "deny", "minimal"} {
				got, err := NormalizeReasoningEffortMappings(platform, []ReasoningEffortMapping{{From: " " + strings.ToUpper(source) + " ", To: "high"}})
				require.NoError(t, err)
				require.Equal(t, []ReasoningEffortMapping{{From: source, To: "high"}}, got)
			}
		})
	}
	for _, source := range []string{"", "  ", strings.Repeat("x", 65), "bad\x00value", "bad\nvalue"} {
		_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: source, To: "high"}})
		require.Error(t, err)
	}
	_, err := NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: "hight", To: "hight"}})
	require.Error(t, err)
	_, err = NormalizeReasoningEffortMappings(PlatformOpenAI, []ReasoningEffortMapping{{From: "hight", To: "high"}, {From: " HIGHT ", To: "low"}})
	require.ErrorContains(t, err, "duplicate")
}

func TestCustomReasoningEffortMappingApplication(t *testing.T) {
	for _, field := range []struct{ format, path string }{
		{`"reasoning_effort":%q`, "reasoning_effort"},
		{`"reasoning":{"effort":%q}`, "reasoning.effort"},
		{`"output_config":{"effort":%q}`, "output_config.effort"},
	} {
		t.Run(field.path, func(t *testing.T) {
			body := []byte(`{ "model":"gpt-test", ` + fmt.Sprintf(field.format, "HIGHT") + `, "keep":"original" }`)
			mappings := []ReasoningEffortMapping{{From: "hight", To: "high", MatchType: "prefix", Model: "gpt"}}
			got, changed, err := ApplyReasoningEffortPolicy(body, "", mappings, "")
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "high", gjson.GetBytes(got, field.path).String())
			require.Equal(t, "original", gjson.GetBytes(got, "keep").String())
			got, changed, err = ApplyReasoningEffortPolicy(body, "medium", mappings, "")
			require.NoError(t, err)
			require.True(t, changed)
			require.Equal(t, "medium", gjson.GetBytes(got, field.path).String())
			_, _, err = ApplyReasoningEffortPolicy(body, "medium", mappings, ReasoningEffortOverLimitDeny)
			var overLimit *ReasoningEffortOverLimitError
			require.ErrorAs(t, err, &overLimit)
			mappings[0].To = ReasoningEffortMappingDeny
			_, _, err = ApplyReasoningEffortPolicy(body, "", mappings, "")
			var denied *ReasoningEffortMappingDeniedError
			require.ErrorAs(t, err, &denied)
			mappings[0].Model = "other"
			got, changed, err = ApplyReasoningEffortPolicy(body, "medium", mappings, "")
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, body, got)
			got, changed, err = ApplyReasoningEffortPolicy(body, "", nil, "")
			require.NoError(t, err)
			require.False(t, changed)
			require.Equal(t, body, got)
		})
	}
}
