package web

import (
	"strings"
	"testing"
)

func TestNormalizeAIProvider(t *testing.T) {
	cases := map[string]string{
		"":                                      "powerbrain",
		"PowerBrain (gpt-5 - Default, Free)":    "powerbrain",
		"OpenCode (deepseek-v4-flash-free - Free)": "opencode",
		"FX (zai/glm-5.2 - Free)":               "fx",
		"aitopia (gpt-4o-mini - Free)":          "aitopia",
	}
	for input, want := range cases {
		if got := normalizeAIProvider(input); got != want {
			t.Errorf("normalizeAIProvider(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestReadOpenAISSE(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\" world!\"}}]}\n\n" +
		"data: [DONE]\n"
	got, err := readOpenAISSE(strings.NewReader(sse))
	if err != nil {
		t.Fatalf("readOpenAISSE error: %v", err)
	}
	if got != "Hello world!" {
		t.Fatalf("got %q, want %q", got, "Hello world!")
	}
}

func TestReadAitopiaOrOpenAISSE(t *testing.T) {
	// Aitopia map-keyed choices format
	sse := "data: {\"choices\":{\"0\":{\"delta\":{\"content\":\"Hi \"}}}}\n" +
		"data: {\"choices\":{\"0\":{\"delta\":{\"content\":\"there\"}}}}\n" +
		"data: [DONE]\n"
	got, err := readAitopiaOrOpenAISSE(strings.NewReader(sse))
	if err != nil {
		t.Fatalf("readAitopiaOrOpenAISSE error: %v", err)
	}
	if got != "Hi there" {
		t.Fatalf("got %q, want %q", got, "Hi there")
	}
}
