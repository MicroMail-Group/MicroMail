package web

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestGenerateWithFallback(t *testing.T) {
	messages := []AIChatMessage{{Role: "user", Content: "Hello"}}

	t.Run("falls back until a provider succeeds", func(t *testing.T) {
		var seen []string
		var seenModels []string
		caller := func(ctx context.Context, prov, model string, msgs []AIChatMessage, maxTokens int) (string, error) {
			seen = append(seen, prov)
			seenModels = append(seenModels, model)
			switch prov {
			case "aitopia":
				return "", errors.New("upstream 503")
			case "powerbrain":
				return "   \n\t  ", nil // empty should also trigger fallback
			case "opencode":
				return "  Here is your reply.  ", nil
			default:
				return "", errors.New("unexpected call")
			}
		}

		resp, err := generateWithFallback(context.Background(), "aitopia", "custom-model", messages, 256, caller)
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		if resp.Provider != "opencode" {
			t.Fatalf("expected provider opencode, got %q", resp.Provider)
		}
		if resp.Text != "Here is your reply." {
			t.Fatalf("expected trimmed text, got %q", resp.Text)
		}
		wantOrder := []string{"aitopia", "powerbrain", "opencode"}
		if !reflect.DeepEqual(seen, wantOrder) {
			t.Fatalf("expected call order %v, got %v", wantOrder, seen)
		}
		if !reflect.DeepEqual(resp.TriedProviders, wantOrder) {
			t.Fatalf("expected TriedProviders %v, got %v", wantOrder, resp.TriedProviders)
		}
		if seenModels[0] != "custom-model" || seenModels[1] != freeAIProviders["powerbrain"].defaultModel {
			t.Fatalf("unexpected models passed: %v", seenModels)
		}
	})

	t.Run("returns error when all providers fail", func(t *testing.T) {
		caller := func(ctx context.Context, prov, model string, msgs []AIChatMessage, maxTokens int) (string, error) {
			return "", errors.New(prov + " unavailable")
		}

		resp, err := generateWithFallback(context.Background(), "", "", messages, 128, caller)
		if err == nil {
			t.Fatal("expected error when all providers fail")
		}
		wantOrder := []string{"powerbrain", "aitopia", "opencode", "fx"}
		if !reflect.DeepEqual(resp.TriedProviders, wantOrder) {
			t.Fatalf("expected all 4 providers tried (%v), got %v", wantOrder, resp.TriedProviders)
		}
	})
}
