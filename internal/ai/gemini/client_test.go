package gemini

import (
	"errors"
	"testing"
	"time"

	"github.com/deusflow/News/internal/ai"
)

func TestIsTransient503OrOverload(t *testing.T) {
	transient := []string{
		"Error 503, Message: This model is currently experiencing high demand., Status: UNAVAILABLE",
		"Error 504, Message: Deadline expired before operation could complete., Status: DEADLINE_EXCEEDED",
		"context deadline exceeded",
	}
	for _, msg := range transient {
		if !isTransient503OrOverload(errors.New(msg)) {
			t.Errorf("expected transient match for %q", msg)
		}
	}

	if isTransient503OrOverload(errors.New("Error 400, Message: Invalid API key")) {
		t.Errorf("expected 400 invalid API key not to be treated as transient overload")
	}
}

func TestIsThinkingConfigUnsupported(t *testing.T) {
	if !isThinkingConfigUnsupported(errors.New("Error 400, Message: thinkingLevel is not supported by this model, Status: INVALID_ARGUMENT")) {
		t.Fatal("expected unsupported thinkingLevel 400 error to be detected")
	}
	if isThinkingConfigUnsupported(errors.New("Error 503, Message: UNAVAILABLE")) {
		t.Fatal("expected 503 not to match thinking config unsupported")
	}
}

func TestNewSingleModelClient_IndependentNameAndNoInternalFallbacks(t *testing.T) {
	c, err := NewSingleModelClient([]string{"dummy-key-1", "dummy-key-2"}, "gemini-helium")
	if err != nil {
		t.Fatalf("NewSingleModelClient() error = %v", err)
	}
	if got := c.Name(); got != "gemini:gemini-helium" {
		t.Fatalf("Name() = %q, want %q", got, "gemini:gemini-helium")
	}
	if len(c.fallbackModels) != 0 {
		t.Fatalf("expected no internal fallback models on single-model client, got %v", c.fallbackModels)
	}

	// Transient 503/504 failure must produce 45s retry (not 5m exhaustion)
	transientErr := c.classifyFinalFailure(false, false, errors.New("503 UNAVAILABLE"))
	perr, ok := ai.AsProviderError(transientErr)
	if !ok || perr.RetryAfter != 45*time.Second {
		t.Fatalf("expected 45s RetryAfter for transient overload, got %+v", perr)
	}

	// Quota 429 failure must produce 5m cooldown
	quotaErr := c.classifyFinalFailure(true, false, errors.New("429 RESOURCE_EXHAUSTED"))
	perrQuota, ok := ai.AsProviderError(quotaErr)
	if !ok || perrQuota.RetryAfter != 5*time.Minute {
		t.Fatalf("expected 5m RetryAfter for quota exhaustion, got %+v", perrQuota)
	}

	// 404 not found must be permanent
	notFoundErr := c.classifyFinalFailure(false, true, errors.New("404 NOT_FOUND"))
	perr404, ok := ai.AsProviderError(notFoundErr)
	if !ok || perr404.Kind != ai.ErrorKindPermanent {
		t.Fatalf("expected ErrorKindPermanent for 404, got %+v", perr404)
	}
}
