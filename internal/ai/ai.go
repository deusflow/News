package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Response - единый формат ответа от любого AI
type Response struct {
	Summary        string   `json:"summary"`
	Danish         string   `json:"danish"`
	Ukrainian      string   `json:"ukrainian"`
	TitleDanish     string   `json:"title_danish"`
	TitleUkrainian  string   `json:"title_ukrainian"`
	StoryClusterKey string   `json:"story_cluster_key"`
	ConcreteAnchor  string   `json:"concrete_anchor"`
	Mood            string   `json:"mood"`
	Category        string   `json:"category"` // AI выбирает из фиксированного списка в prompt
	Tags            []string `json:"tags"`
	TLDR            string   `json:"tldr"`
	FunFact         string   `json:"fun_fact"`
	WhyItMatters    string   `json:"why_it_matters"`
	IsExclusive     bool     `json:"is_exclusive"`
	IsLongread      bool     `json:"is_longread"`
	AudienceScore   int      `json:"audience_score"`
}

// UnmarshalJSON tolerates LLMs returning story_cluster_key as either a hyphenated string
// or a JSON array of keywords (e.g. ["denmark", "school", "reform"]).
func (r *Response) UnmarshalJSON(data []byte) error {
	type responseAlias Response
	aux := struct {
		*responseAlias
		RawStoryClusterKey json.RawMessage `json:"story_cluster_key"`
	}{
		responseAlias: (*responseAlias)(r),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if len(aux.RawStoryClusterKey) > 0 && string(aux.RawStoryClusterKey) != "null" {
		var s string
		if err := json.Unmarshal(aux.RawStoryClusterKey, &s); err == nil {
			r.StoryClusterKey = s
		} else {
			var arr []string
			if err := json.Unmarshal(aux.RawStoryClusterKey, &arr); err == nil {
				cleaned := make([]string, 0, len(arr))
				for _, part := range arr {
					if p := strings.TrimSpace(part); p != "" {
						cleaned = append(cleaned, p)
					}
				}
				r.StoryClusterKey = strings.Join(cleaned, "-")
			}
		}
	}
	return nil
}

// validMoods — whitelist допустимых значений mood.
var validMoods = map[string]bool{
	"positive": true,
	"negative": true,
	"neutral":  true,
	"shocking": true,
	"urgent":   true,
}

// Validate проверяет обязательные поля ответа AI и нормализует значения.
// Если обязательное поле пустое — возвращает ошибку (новость будет пропущена).
// Если mood невалидный — тихо заменяет на "neutral" вместо падения.
func (r *Response) Validate() error {
	if strings.TrimSpace(r.Danish) == "" {
		return fmt.Errorf("AI returned empty danish text")
	}
	if strings.TrimSpace(r.Ukrainian) == "" {
		return fmt.Errorf("AI returned empty ukrainian text")
	}
	if strings.TrimSpace(r.TLDR) == "" {
		return fmt.Errorf("AI returned empty tldr")
	}

	// Нормализуем mood: приводим к lowercase, при неизвестном значении — fallback
	r.Mood = strings.ToLower(strings.TrimSpace(r.Mood))
	if !validMoods[r.Mood] {
		r.Mood = "neutral"
	}

	// category нормализуем (валидация через news.ValidateCategory происходит в news.go)
	r.Category = strings.ToLower(strings.TrimSpace(r.Category))

	r.StoryClusterKey = strings.ToLower(strings.TrimSpace(r.StoryClusterKey))
	r.ConcreteAnchor = strings.TrimSpace(r.ConcreteAnchor)

	r.WhyItMatters = strings.TrimSpace(r.WhyItMatters)

	// Clamp audience_score into 1..12 if provided outside range.
	if r.AudienceScore < 1 {
		r.AudienceScore = 1
	} else if r.AudienceScore > 12 {
		r.AudienceScore = 12
	}

	return nil
}

// Provider - интерфейс, который должны реализовать все модели
type Provider interface {
	Name() string
	Generate(ctx context.Context, title, content, systemPrompt, userPrompt string) (*Response, error)
	GenerateRaw(ctx context.Context, systemPrompt, userPrompt string) (string, error)
	Close()
}

// ResponseValidator validates a generated AI response (e.g. Ukrainian purity, number grounding).
// Returning a non-nil error causes a ValidatingProvider to fall back to the next provider.
type ResponseValidator func(*Response) error

// ValidatingProvider is an optional extension implemented by Manager that automatically retries
// the next provider in the fallback chain when the caller's quality validator rejects a response.
type ValidatingProvider interface {
	Provider
	GenerateValidated(ctx context.Context, title, content, systemPrompt, userPrompt string, validate ResponseValidator) (*Response, error)
}

// RoutineProvider is an optional extension implemented by Manager for lightweight routine tasks
// (such as headline triage). It prioritizes fast/cheap models first so top translation models
// preserve their quota for actual news translation and editorial writing, falling back to top
// models only when all routine providers are unavailable.
type RoutineProvider interface {
	Provider
	GenerateRoutine(ctx context.Context, systemPrompt, userPrompt string) (string, error)
}

// ErrorKind classifies provider failures for resilient fallback decisions.
type ErrorKind string

const (
	ErrorKindUnknown     ErrorKind = "unknown"
	ErrorKindRateLimited ErrorKind = "rate_limited"
	ErrorKindTemporary   ErrorKind = "temporary"
	ErrorKindPermanent   ErrorKind = "permanent"
)

// ProviderError carries structured metadata about AI provider failures.
type ProviderError struct {
	Provider   string
	Kind       ErrorKind
	RetryAfter time.Duration
	Err        error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "provider error"
	}
	if e.Provider == "" {
		return fmt.Sprintf("provider %s", e.Kind)
	}
	if e.Err == nil {
		return fmt.Sprintf("provider=%s kind=%s", e.Provider, e.Kind)
	}
	return fmt.Sprintf("provider=%s kind=%s: %v", e.Provider, e.Kind, e.Err)
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ParseRetryAfterSeconds extracts retry delay from mixed provider error texts.
func ParseRetryAfterSeconds(text string) (int, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, false
	}
	lower := strings.ToLower(text)

	re := regexp.MustCompile(`(?i)(?:retry|try\s+again)(?:\s*(?:in|after))?\s*[:=]?\s*(?:(\d+)\s*m\s*)?(\d+(?:\.\d+)?)\s*s\b`)
	if m := re.FindStringSubmatch(lower); len(m) >= 3 {
		total := 0.0
		if m[1] != "" {
			if mins, err := strconv.Atoi(m[1]); err == nil {
				total += float64(mins * 60)
			}
		}
		if f, err := strconv.ParseFloat(m[2], 64); err == nil {
			total += f
			return int(total + 0.5), true
		}
	}

	re2 := regexp.MustCompile(`(?i)(\d+)\s*seconds`)
	if m := re2.FindStringSubmatch(lower); len(m) >= 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			return v, true
		}
	}

	// Gemini errors often include retry_delay:"6s".
	re3 := regexp.MustCompile(`(?i)retry[_\s-]*delay\s*[:=]\s*"?(\d+)s"?`)
	if m := re3.FindStringSubmatch(lower); len(m) >= 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			return v, true
		}
	}

	return 0, false
}

// NewRateLimitedError wraps provider errors with typed rate-limit metadata.
func NewRateLimitedError(provider string, err error, retryAfter time.Duration) error {
	return &ProviderError{
		Provider:   provider,
		Kind:       ErrorKindRateLimited,
		RetryAfter: retryAfter,
		Err:        err,
	}
}

// AsProviderError unwraps a ProviderError if present.
func AsProviderError(err error) (*ProviderError, bool) {
	if err == nil {
		return nil, false
	}
	var perr *ProviderError
	if ok := errors.As(err, &perr); ok && perr != nil {
		return perr, true
	}
	return nil, false
}

var thinkBlockRegex = regexp.MustCompile(`(?is)<think>.*?</think>`)

// StripCodeFence removes reasoning <think> blocks and surrounding markdown code fences (e.g. ```html ... ``` or ``` ... ```).
func StripCodeFence(raw string) string {
	raw = thinkBlockRegex.ReplaceAllString(raw, "")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if start := strings.Index(raw, "```"); start >= 0 {
		afterFence := raw[start+3:]
		if nl := strings.IndexByte(afterFence, '\n'); nl >= 0 {
			afterFence = afterFence[nl+1:]
		}
		if end := strings.Index(afterFence, "```"); end >= 0 {
			return strings.TrimSpace(afterFence[:end])
		}
		return strings.TrimSpace(afterFence)
	}
	return raw
}

// SanitizeJSON strips markdown code fences (```json ... ``` or ``` ... ```),
// preambles, and epilogues, extracting the outermost JSON object ({ ... }) or array ([ ... ]).
func SanitizeJSON(raw string) string {
	raw = StripCodeFence(raw)
	if raw == "" {
		return ""
	}

	// 2. Find outermost JSON delimiters ({...} or [...])
	firstBrace := strings.IndexByte(raw, '{')
	firstBracket := strings.IndexByte(raw, '[')

	startIdx := -1
	endIdx := -1

	if firstBrace >= 0 && (firstBracket < 0 || firstBrace < firstBracket) {
		lastBrace := strings.LastIndexByte(raw, '}')
		if lastBrace > firstBrace {
			startIdx = firstBrace
			endIdx = lastBrace + 1
		}
	} else if firstBracket >= 0 {
		lastBracket := strings.LastIndexByte(raw, ']')
		if lastBracket > firstBracket {
			startIdx = firstBracket
			endIdx = lastBracket + 1
		}
	}

	if startIdx >= 0 && endIdx > startIdx {
		return strings.TrimSpace(raw[startIdx:endIdx])
	}

	return strings.TrimSpace(raw)
}
