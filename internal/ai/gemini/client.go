package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/deusflow/News/internal/ai"
	"github.com/deusflow/News/internal/config"
	"github.com/deusflow/News/internal/logger"
	"google.golang.org/genai"
)

// perAttemptTimeout caps each single Gemini API call so a hung 503/connection
// never stalls the entire GitHub Actions job.
const perAttemptTimeout = 20 * time.Second

// Client wraps the Gemini unified genai SDK clients with API key rotation and optional model fallback.
type Client struct {
	clients        []*genai.Client
	modelName      string
	fallbackModels []string
	singleModel    bool
	keyIdx         int
}

func newGenAIClients(apiKeys []string) ([]*genai.Client, error) {
	ctx := context.Background()
	var clients []*genai.Client

	for _, key := range apiKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		c, err := genai.NewClient(ctx, &genai.ClientConfig{
			APIKey:  key,
			Backend: genai.BackendGeminiAPI,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create gemini client: %v", err)
		}

		clients = append(clients, c)
	}

	if len(clients) == 0 {
		return nil, fmt.Errorf("no valid gemini api keys provided")
	}
	return clients, nil
}

// NewClient creates a Gemini client for legacy bare "gemini" config with built-in fallback models.
func NewClient(apiKeys []string, modelName string) (*Client, error) {
	if modelName == "" {
		modelName = config.DefaultGeminiModel
	}

	clients, err := newGenAIClients(apiKeys)
	if err != nil {
		return nil, err
	}

	var fallbacks []string
	// gemini-2.5-flash is deprecated; use official Gemini 4 Helium + 3.8 Flash + stable 3.5/3.1 Flash-Lite fallbacks.
	for _, fb := range []string{"gemini-helium", "gemini-3.8-flash", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite"} {
		if !strings.EqualFold(fb, modelName) {
			fallbacks = append(fallbacks, fb)
		}
	}

	return &Client{
		clients:        clients,
		modelName:      modelName,
		fallbackModels: fallbacks,
	}, nil
}

// NewSingleModelClient creates a Gemini client pinned to a single model (still rotating across all API keys),
// with its own provider name ("gemini:<model>"), quota counter, and cooldown inside ai.Manager.
func NewSingleModelClient(apiKeys []string, modelName string) (*Client, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = config.DefaultGeminiModel
	}

	clients, err := newGenAIClients(apiKeys)
	if err != nil {
		return nil, err
	}

	return &Client{
		clients:     clients,
		modelName:   modelName,
		singleModel: true,
	}, nil
}

func (c *Client) Name() string {
	if c.singleModel && c.modelName != "" {
		return "gemini:" + c.modelName
	}
	if c.modelName != "" && c.modelName != config.DefaultGeminiModel {
		return "gemini:" + c.modelName
	}
	return "gemini"
}

func (c *Client) Close() {
	// genai.Client uses standard HTTP transport under the hood without explicit Close requirements
}

func isTransient503OrOverload(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "503") ||
		strings.Contains(lower, "504") ||
		strings.Contains(lower, "unavailable") ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "high demand") ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "deadline_exceeded") ||
		strings.Contains(lower, "deadline expired") ||
		strings.Contains(lower, "context deadline")
}

func isQuotaOrRateLimit(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "429") ||
		strings.Contains(lower, "rate") ||
		strings.Contains(lower, "quota") ||
		strings.Contains(lower, "resource_exhausted")
}

func isThinkingConfigUnsupported(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	return (strings.Contains(lower, "400") || strings.Contains(lower, "invalid_argument") || strings.Contains(lower, "unsupported")) &&
		strings.Contains(lower, "thinking")
}

func (c *Client) classifyFinalFailure(hadQuota, hadNotFound bool, lastErr error) error {
	if hadNotFound && !hadQuota {
		return &ai.ProviderError{
			Provider:   c.Name(),
			Kind:       ai.ErrorKindPermanent,
			RetryAfter: 5 * time.Minute,
			Err:        fmt.Errorf("gemini model %s unavailable (404): %w", c.modelName, lastErr),
		}
	}
	if hadQuota {
		return ai.NewRateLimitedError(
			c.Name(),
			fmt.Errorf("gemini model %s quota exhausted across %d key(s): %w", c.modelName, len(c.clients), lastErr),
			5*time.Minute,
		)
	}
	return ai.NewRateLimitedError(
		c.Name(),
		fmt.Errorf("gemini model %s temporarily overloaded/timed out across keys: %w", c.modelName, lastErr),
		45*time.Second,
	)
}

func (c *Client) Generate(ctx context.Context, title, content, systemPrompt, userPrompt string) (*ai.Response, error) {
	logger.Debug("🔄 Gemini Generate", "title", title, "content_length", len(content), "model", c.modelName)

	modelsToTry := append([]string{c.modelName}, c.fallbackModels...)
	attempts := len(c.clients)
	var (
		hadQuota    bool
		hadNotFound bool
		lastErr     error
	)

	for modelIdx, activeModel := range modelsToTry {
		isLastModel := modelIdx == len(modelsToTry)-1
		for i := 0; i < attempts; i++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			client := c.clients[c.keyIdx]

			cfg := &genai.GenerateContentConfig{
				Temperature:      genai.Ptr[float32](0.3),
				ResponseMIMEType: "application/json",
				// Keep thinking level minimal on Gemini 3.x/4 thinking models so news translation finishes
				// in a few seconds instead of burning 20s on reasoning and hitting 504 DEADLINE_EXCEEDED.
				ThinkingConfig: &genai.ThinkingConfig{
					ThinkingLevel: genai.ThinkingLevelMinimal,
				},
			}
			if strings.TrimSpace(systemPrompt) != "" {
				cfg.SystemInstruction = &genai.Content{
					Parts: []*genai.Part{{Text: systemPrompt}},
				}
			}

			attemptCtx, cancel := context.WithTimeout(ctx, perAttemptTimeout)
			resp, err := client.Models.GenerateContent(attemptCtx, activeModel, genai.Text(userPrompt), cfg)
			cancel()

			if err != nil && isThinkingConfigUnsupported(err) {
				logger.Warn("Gemini model rejected ThinkingConfig, retrying with default config", "model", activeModel)
				cfg.ThinkingConfig = nil
				attemptCtx, cancel = context.WithTimeout(ctx, perAttemptTimeout)
				resp, err = client.Models.GenerateContent(attemptCtx, activeModel, genai.Text(userPrompt), cfg)
				cancel()
			}

			if err == nil {
				if len(resp.Candidates) == 0 || resp.Candidates[0].Content == nil || len(resp.Candidates[0].Content.Parts) == 0 {
					logger.Error("❌ Gemini Empty Response", "title", title, "model", activeModel)
					return nil, fmt.Errorf("gemini returned empty response")
				}

				rawText := resp.Text()
				jsonText := ai.SanitizeJSON(rawText)

				var data ai.Response
				if err := json.Unmarshal([]byte(jsonText), &data); err != nil {
					logger.Error("❌ Gemini JSON Parse Error", "raw", jsonText, "error", err)
					return nil, fmt.Errorf("failed to parse JSON: %w", err)
				}

				logger.Debug("✅ Gemini Success", "title", title, "model", activeModel, "key_idx", c.keyIdx)
				return &data, nil
			}

			lastErr = err
			logger.Error("❌ Gemini API Error", "title", title, "model", activeModel, "key_idx", c.keyIdx, "error", err)

			// If Google's model cluster is globally overloaded (503 / timeout), rotating keys on the same model
			// wastes time — jump to the next fallback model. On the last model, try one extra key before returning.
			if isTransient503OrOverload(err) {
				c.keyIdx = (c.keyIdx + 1) % len(c.clients)
				// Brief 2s pause lets 1-2s Google demand spikes clear before hitting the next key/model
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if isLastModel && i == 0 && attempts > 1 {
					logger.Warn("Gemini model hit transient 503/504; trying next key once before cooldown.",
						"model", activeModel,
						"next_key_idx", c.keyIdx)
					continue
				}
				logger.Warn("Gemini model cluster overloaded/timed out (503/504). Switching to next model.",
					"failed_model", activeModel,
					"next_key_idx", c.keyIdx)
				break
			}

			if isQuotaOrRateLimit(err) {
				hadQuota = true
				c.keyIdx = (c.keyIdx + 1) % len(c.clients)
				logger.Warn("Gemini quota/rate limit hit. Switching key.", "model", activeModel, "next_key_idx", c.keyIdx)
				continue
			}

			// If a model is not found (404), stop retrying keys for this model
			if strings.Contains(strings.ToLower(err.Error()), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
				hadNotFound = true
				break
			}

			return nil, fmt.Errorf("gemini generate error: %w", err)
		}
	}

	return nil, c.classifyFinalFailure(hadQuota, hadNotFound, lastErr)
}

// GenerateRaw returns raw text output for lightweight triage or editorial generation without enforcing JSON schema.
func (c *Client) GenerateRaw(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	modelsToTry := append([]string{c.modelName}, c.fallbackModels...)
	attempts := len(c.clients)
	var (
		hadQuota    bool
		hadNotFound bool
		lastErr     error
	)

	for modelIdx, activeModel := range modelsToTry {
		isLastModel := modelIdx == len(modelsToTry)-1
		for i := 0; i < attempts; i++ {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			client := c.clients[c.keyIdx]

			cfg := &genai.GenerateContentConfig{
				Temperature: genai.Ptr[float32](0.2),
				// Headline triage needs minimal thinking for fast latency.
				ThinkingConfig: &genai.ThinkingConfig{
					ThinkingLevel: genai.ThinkingLevelMinimal,
				},
			}
			if strings.TrimSpace(systemPrompt) != "" {
				cfg.SystemInstruction = &genai.Content{
					Parts: []*genai.Part{{Text: systemPrompt}},
				}
			}

			attemptCtx, cancel := context.WithTimeout(ctx, perAttemptTimeout)
			resp, err := client.Models.GenerateContent(attemptCtx, activeModel, genai.Text(userPrompt), cfg)
			cancel()

			if err != nil && isThinkingConfigUnsupported(err) {
				cfg.ThinkingConfig = nil
				attemptCtx, cancel = context.WithTimeout(ctx, perAttemptTimeout)
				resp, err = client.Models.GenerateContent(attemptCtx, activeModel, genai.Text(userPrompt), cfg)
				cancel()
			}

			if err == nil {
				if len(resp.Candidates) == 0 || resp.Candidates[0].Content == nil || len(resp.Candidates[0].Content.Parts) == 0 {
					return "", fmt.Errorf("gemini returned empty response")
				}

				return resp.Text(), nil
			}

			lastErr = err
			if isTransient503OrOverload(err) {
				c.keyIdx = (c.keyIdx + 1) % len(c.clients)
				if isLastModel && i == 0 && attempts > 1 {
					continue
				}
				break
			}

			if isQuotaOrRateLimit(err) {
				hadQuota = true
				c.keyIdx = (c.keyIdx + 1) % len(c.clients)
				continue
			}

			if strings.Contains(strings.ToLower(err.Error()), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
				hadNotFound = true
				break
			}

			return "", fmt.Errorf("gemini generate error: %w", err)
		}
	}

	return "", c.classifyFinalFailure(hadQuota, hadNotFound, lastErr)
}
