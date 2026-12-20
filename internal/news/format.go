package news

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	youtubeURLRegex = regexp.MustCompile(`https?://(?:www\.)?(?:youtube\.com/watch\?v=[^\s<]+|youtu\.be/[^\s<]+)`)
)


// ──────────────────────────────────────────────────────────────────────
// formatHeader — строка ТЕМЫ (перша строка поста).
//
//	💻 ТЕХНОЛОГІЇ
//	🏙️ VIBORG
//	🇺🇦 ВАЖЛИВО ДЛЯ УКРАЇНЦІВ
//
// ──────────────────────────────────────────────────────────────────────
func formatHeader(n News) string {
	cat := ValidateCategory(n.Category)
	header := fmt.Sprintf("%s <b>%s</b>", CategoryEmoji(cat), CategoryLabel(cat))
	if n.ReplyToMessageID > 0 {
		header += " • 🔄 <b>ОНОВЛЕННЯ</b>"
	}
	if n.IsExclusive {
		header += "\n💎 <b>Ексклюзив (знайдено лише тут)</b>"
	}
	return header
}

// ──────────────────────────────────────────────────────────────────────
// formatTags — хештеги одной строкой.
//
//	#оборона #Данія #рекрутинг
//
// ──────────────────────────────────────────────────────────────────────
func formatTags(tags []string) string {
	var out []string
	for _, t := range tags {
		t = strings.TrimSpace(strings.TrimPrefix(t, "#"))
		if t != "" {
			out = append(out, "#"+strings.ReplaceAll(t, " ", "_"))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, " ")
}

// ──────────────────────────────────────────────────────────────────────
// removeTitleFromSummary — если AI повторил заголовок в начале body,
// убираем его, чтобы не было дубля.
// ──────────────────────────────────────────────────────────────────────
func removeTitleFromSummary(summary, title string) string {
	if summary == "" || title == "" {
		return summary
	}
	summary = strings.TrimSpace(summary)
	title = strings.TrimSpace(title)

	normalizedTitle := strings.TrimRight(strings.ToLower(title), ".!?:;,-–—")
	if normalizedTitle == "" {
		return summary
	}

	summaryLower := strings.ToLower(summary)
	if strings.HasPrefix(summaryLower, normalizedTitle) {
		summaryRunes := []rune(summary)
		titleRunes := []rune(normalizedTitle)
		if len(summaryRunes) >= len(titleRunes) {
			rest := string(summaryRunes[len(titleRunes):])
			rest = strings.TrimLeft(rest, ".!?:;,:-–— \n\t")
			if rest != "" {
				return strings.TrimSpace(rest)
			}
		}
	}
	return summary
}

// normalizeVideoLinksForTelegram removes raw YouTube URLs from the middle of text.
// These URLs are then added separately as plain text at the end,
// allowing Telegram to generate native preview with 100% reliability.
func normalizeVideoLinksForTelegram(text string) string {
	if strings.TrimSpace(text) == "" {
		return text
	}
	// Remove YouTube URLs from the body — they'll be appended separately
	text = youtubeURLRegex.ReplaceAllString(text, "")
	// Clean up extra spaces/newlines that might be left
	text = strings.Join(strings.Fields(text), " ")
	return text
}

// ExtractVideoURL returns the first YouTube URL found in news fields.
func ExtractVideoURL(n News) string {
	if strings.TrimSpace(n.VideoURL) != "" {
		return strings.TrimRight(strings.TrimSpace(n.VideoURL), ".,;:!?)")
	}
	searchSpace := []string{
		n.Title,
		n.Summary,
		n.SummaryDanish,
		n.SummaryUkrainian,
		n.Content,
	}
	for _, part := range searchSpace {
		if part == "" {
			continue
		}
		if u := youtubeURLRegex.FindString(part); u != "" {
			return strings.TrimRight(strings.TrimSpace(u), ".,;:!?)")
		}
	}
	return ""
}

// formatWhyItMattersHeader returns the headline for the practical impact block.
// It alternates between "💡 <b>Що це означає:</b> " and "🧭 <b>Чому це важливо:</b> "
// depending on category relevance and title seed for visual variety.
func formatWhyItMattersHeader(n News) string {
	cat := strings.ToLower(n.Category)
	switch cat {
	case "economy", "money", "society", "work", "transport", "lifestyle", "tech", "prices", "taxes":
		return "💡 <b>Що це означає:</b> "
	case "politics", "war", "world":
		if len(n.Title)%2 == 0 {
			return "🧭 <b>Чому це важливо:</b> "
		}
		return "💡 <b>Що це означає:</b> "
	default:
		if len(n.Title)%2 == 0 {
			return "💡 <b>Що це означає:</b> "
		}
		return "🧭 <b>Чому це важливо:</b> "
	}
}

// cleanWhyItMatters strips redundant leading prefixes if the AI generated them.
func cleanWhyItMatters(text string) string {
	text = strings.TrimSpace(text)
	prefixes := []string{
		"що це означає для вас:",
		"що це означає:",
		"чому це важливо для вас:",
		"чому це важливо:",
		"значення для українців:",
		"практичне значення:",
	}
	lower := strings.ToLower(text)
	for _, p := range prefixes {
		if strings.HasPrefix(lower, p) {
			text = strings.TrimSpace(text[len(p):])
			break
		}
	}
	text = strings.TrimLeft(text, ":-—– ")
	return strings.TrimSpace(text)
}

// cleanFunFactPrefix strips leading flag or lightbulb emojis if the AI included them,
// preventing double emojis like "🇩🇰 🇩🇰" or "💡 💡" when buildExpandableBlockquote adds its own icon.
func cleanFunFactPrefix(fact string) string {
	fact = strings.TrimSpace(fact)
	leadingIcons := []string{"🇩🇰", "🇺🇦", "💡", "🧭", "📌", "ℹ️"}
	changed := true
	for changed {
		changed = false
		for _, icon := range leadingIcons {
			if strings.HasPrefix(fact, icon) {
				fact = strings.TrimSpace(strings.TrimPrefix(fact, icon))
				changed = true
			}
		}
	}
	return fact
}

// buildExpandableBlockquote builds the expandable blockquote with why-it-matters and fun fact.
func buildExpandableBlockquote(n News, why, fact string) string {
	why = cleanWhyItMatters(why)
	fact = cleanFunFactPrefix(fact)
	if why == "" && fact == "" {
		return ""
	}

	var extra strings.Builder
	whyHeader := formatWhyItMattersHeader(n)

	if why != "" {
		extra.WriteString(whyHeader)
		extra.WriteString(why)
	}
	if fact != "" {
		if extra.Len() > 0 {
			extra.WriteString("\n\n")
			if strings.HasPrefix(whyHeader, "💡") {
				extra.WriteString("🇩🇰 <i>")
			} else {
				extra.WriteString("💡 <i>")
			}
		} else {
			extra.WriteString("💡 <i>")
		}
		extra.WriteString(fact)
		extra.WriteString("</i>")
	}

	if extra.Len() == 0 {
		return ""
	}
	return "<blockquote expandable>" + extra.String() + "</blockquote>"
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeNewsForFormatting(n News) News {
	n.TLDR = sanitizeAIField(n.TLDR)
	n.FunFact = sanitizeAIField(n.FunFact)
	n.WhyItMatters = sanitizeAIField(n.WhyItMatters)
	n.SummaryDanish = sanitizeAIField(n.SummaryDanish)
	n.SummaryUkrainian = sanitizeAIField(n.SummaryUkrainian)
	n.TitleDanish = sanitizeAIField(firstNonEmptyString(n.TitleDanish, n.Title))
	n.TitleUkrainian = sanitizeAIField(firstNonEmptyString(n.TitleUkrainian, n.Title))
	return n
}

func formatHeaderBlock(n News) string {
	var b strings.Builder
	b.WriteString(formatHeader(n))
	if tldr := strings.TrimSpace(n.TLDR); tldr != "" {
		b.WriteString("\n\n💬 <b>")
		b.WriteString(tldr)
		b.WriteString("</b>")
	}
	return b.String()
}

func formatLangBlock(flag, title, summary string) string {
	var b strings.Builder
	b.WriteString(flag)
	b.WriteString(" <b>")
	b.WriteString(title)
	b.WriteString("</b>")
	if body := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(summary, title))); body != "" {
		b.WriteString("\n")
		b.WriteString(body)
	}
	return b.String()
}

type postFormatOptions struct {
	includeHeader bool
	why           string
	fact          string
	tags          string
	videoURL      string
}

func buildFormattedPost(n News, opts postFormatOptions) string {
	parts := make([]string, 0, 6)
	if opts.includeHeader {
		parts = append(parts, formatHeaderBlock(n))
	}
	parts = append(parts,
		formatLangBlock("🇩🇰", n.TitleDanish, n.SummaryDanish),
		formatLangBlock("🇺🇦", n.TitleUkrainian, n.SummaryUkrainian),
	)
	if bq := buildExpandableBlockquote(n, opts.why, opts.fact); bq != "" {
		parts = append(parts, bq)
	}
	if opts.tags != "" {
		parts = append(parts, opts.tags)
	}
	if opts.videoURL != "" {
		parts = append(parts, opts.videoURL)
	}
	return strings.Join(parts, "\n\n")
}

// FormatNewsWithImage formats a full bilingual Telegram message (up to 4096 chars).
func FormatNewsWithImage(n News) string {
	n = sanitizeNewsForFormatting(n)
	return buildFormattedPost(n, postFormatOptions{
		includeHeader: true,
		why:           n.WhyItMatters,
		fact:          n.FunFact,
		tags:          formatTags(n.Tags),
		videoURL:      ExtractVideoURL(n),
	})
}

// FormatLongreadTeaser formats a short photo teaser pointing to the full reply body.
func FormatLongreadTeaser(n News) string {
	n = sanitizeNewsForFormatting(n)
	return formatHeaderBlock(n) + "\n\n👇 <i>Детальний розбір читайте у наступному повідомленні</i>"
}

// FormatLongreadBody formats the full bilingual body reply without duplicating the teaser header or TLDR.
func FormatLongreadBody(n News) string {
	n = sanitizeNewsForFormatting(n)
	return buildFormattedPost(n, postFormatOptions{
		includeHeader: false,
		why:           n.WhyItMatters,
		fact:          n.FunFact,
		tags:          formatTags(n.Tags),
		videoURL:      ExtractVideoURL(n),
	})
}

func buildCaptionCore(n News) string {
	n = sanitizeNewsForFormatting(n)
	return buildFormattedPost(n, postFormatOptions{includeHeader: true})
}

// FormatCaptionForPhoto formats a photo caption within Telegram's 1024-rune limit,
// gracefully shedding optional blocks (fun fact -> tags -> why it matters) before truncating.
func FormatCaptionForPhoto(n News, maxLen int) string {
	n = sanitizeNewsForFormatting(n)

	// Telegram API hard limit for photo captions is 1024 characters.
	// Do NOT raise this above 1024 — Telegram will reject the request with 400.
	if maxLen <= 0 || maxLen > 1024 {
		maxLen = 1024
	}

	core := buildFormattedPost(n, postFormatOptions{includeHeader: true})
	if utf8.RuneCountInString(core) > maxLen {
		return TruncateCaptionHTML(core, maxLen)
	}

	why := strings.TrimSpace(n.WhyItMatters)
	fact := strings.TrimSpace(n.FunFact)
	tags := formatTags(n.Tags)
	videoURL := ExtractVideoURL(n)

	tryVideo := func(s string) string {
		if videoURL != "" {
			withVid := s + "\n\n" + videoURL
			if utf8.RuneCountInString(withVid) <= maxLen {
				return withVid
			}
		}
		return s
	}

	variants := []postFormatOptions{
		{includeHeader: true, why: why, fact: fact, tags: tags},
		{includeHeader: true, why: why, tags: tags},
		{includeHeader: true, why: why},
	}
	for _, opts := range variants {
		if opts.why == "" && opts.fact == "" && opts.tags == "" {
			continue
		}
		candidate := buildFormattedPost(n, opts)
		if utf8.RuneCountInString(candidate) <= maxLen {
			return tryVideo(candidate)
		}
	}

	caption := tryVideo(core)
	if utf8.RuneCountInString(caption) > maxLen {
		caption = TruncateCaptionHTML(caption, maxLen)
	}
	if utf8.RuneCountInString(caption) <= maxLen {
		return caption
	}
	return ""
}

// ShouldUsePhoto возвращает true только если:
//   - у новости есть ImageURL
//   - обязательный текст новости (core: заголовок + DK + UA) полностью помещается в maxLen без обрезки на полуслове
//
// Если контент не влезает — бот автоматически переключится на текстовый режим
// где лимит 4096 символов и новость будет показана полностью на обоих языках.
func ShouldUsePhoto(n News, maxLen int) bool {
	if n.ImageURL == "" {
		return false
	}
	if maxLen <= 0 || maxLen > 1024 {
		maxLen = 1024
	}
	core := buildCaptionCore(n)
	if utf8.RuneCountInString(core) > maxLen {
		return false
	}
	caption := FormatCaptionForPhoto(n, maxLen)
	return caption != ""
}

// TruncateCaptionHTML safely truncates HTML text to fit within maxRunes runes,
// preserving sentence or word boundaries and automatically closing any unclosed HTML tags.
func TruncateCaptionHTML(text string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 1024
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}

	runes := []rune(text)
	// Leave room for closing tags and ellipsis
	target := maxRunes - 25
	if target <= 0 {
		target = maxRunes / 2
	}
	if target > len(runes) {
		target = len(runes)
	}

	truncated := string(runes[:target])

	// Try to find the last clean sentence boundary
	lastSentence := -1
	for _, sep := range []string{".\n", "!\n", "?\n", ". ", "! ", "? "} {
		if idx := strings.LastIndex(truncated, sep); idx > lastSentence {
			lastSentence = idx + len(sep) - 1
		}
	}

	if lastSentence > target/2 {
		truncated = truncated[:lastSentence]
	} else if lastSpace := strings.LastIndexAny(truncated, " \n\t"); lastSpace > target/2 {
		truncated = strings.TrimRight(truncated[:lastSpace], " .,:;!?-–—") + "..."
	}

	// Close any unclosed HTML tags
	truncated = closeUnclosedHTMLTags(truncated)

	// Final safety check: if closing tags pushed it over maxRunes, slice runes hard and close again
	if utf8.RuneCountInString(truncated) > maxRunes {
		hardLimit := maxRunes - 25
		if hardLimit > 0 && hardLimit < len(runes) {
			truncated = closeUnclosedHTMLTags(string(runes[:hardLimit]) + "...")
		}
	}

	return truncated
}

func closeUnclosedHTMLTags(s string) string {
	knownTags := []string{"blockquote", "b", "i", "u", "s", "a", "code", "pre"}
	var opened []string

	lower := strings.ToLower(s)
	i := 0
	for i < len(lower) {
		if lower[i] == '<' {
			end := strings.IndexByte(lower[i:], '>')
			if end < 0 {
				break
			}
			tagContent := lower[i+1 : i+end]
			tagContent = strings.TrimSpace(tagContent)

			if strings.HasPrefix(tagContent, "/") {
				closingTag := strings.TrimPrefix(tagContent, "/")
				fields := strings.Fields(closingTag)
				if len(fields) > 0 {
					tag := fields[0]
					for j := len(opened) - 1; j >= 0; j-- {
						if opened[j] == tag {
							opened = append(opened[:j], opened[j+1:]...)
							break
						}
					}
				}
			} else {
				fields := strings.Fields(tagContent)
				if len(fields) > 0 {
					tagName := fields[0]
					for _, kt := range knownTags {
						if tagName == kt {
							opened = append(opened, tagName)
							break
						}
					}
				}
			}
			i += end + 1
		} else {
			i++
		}
	}

	var sb strings.Builder
	sb.WriteString(s)
	for j := len(opened) - 1; j >= 0; j-- {
		sb.WriteString("</")
		sb.WriteString(opened[j])
		sb.WriteString(">")
	}
	return sb.String()
}

var preEscapedEntityRegex = regexp.MustCompile(`^&(amp|lt|gt|quot|#\d+|#x[0-9a-fA-F]+);`)

func escapeTelegramHTMLText(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			sb.WriteString("&lt;")
		case '>':
			sb.WriteString("&gt;")
		case '&':
			if preEscapedEntityRegex.MatchString(s[i:]) {
				sb.WriteByte('&')
			} else {
				sb.WriteString("&amp;")
			}
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// sanitizeAIField cleans up common AI hallucinations from text fields:
// - Removes unwanted bolding (**)
// - Replaces common wrong flags with the Danish flag if they appear at the start
// - Escapes raw HTML characters (<, >, &) so Telegram's HTML parser never crashes
func sanitizeAIField(s string) string {
	s = strings.TrimSpace(s)
	// Normalize non-breaking hyphens/spaces often emitted by reasoning models
	s = strings.ReplaceAll(s, "\u2011", "-")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "\u202f", " ")
	// Remove markdown bolding and italics
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "*", "")

	// Fix wrong flags at the start (AI sometimes confuses Scandinavian flags)
	wrongFlags := []string{"🇸🇪", "🇳🇴", "🇫🇮", "🇮🇸"}
	for _, flag := range wrongFlags {
		if strings.HasPrefix(s, flag) {
			s = "🇩🇰" + strings.TrimPrefix(s, flag)
		}
	}
	s = escapeTelegramHTMLText(s)
	return strings.TrimSpace(s)
}

// BuildCopyTextSnippet returns a clean plain-text Danish snippet (<= 256 runes)
// for Telegram's CopyTextButton (copy_text) so users can copy the Danish headline/phrase in 1 tap.
func BuildCopyTextSnippet(n News) string {
	dkTitle := strings.TrimSpace(n.TitleDanish)
	if dkTitle == "" {
		dkTitle = strings.TrimSpace(n.Title)
	}
	dkBody := strings.TrimSpace(removeTitleFromSummary(n.SummaryDanish, dkTitle))

	snippet := dkTitle
	if dkBody != "" {
		// Add first sentence of Danish summary if it fits within 256 characters
		firstSentence := dkBody
		if idx := strings.IndexAny(dkBody, ".!?"); idx != -1 && idx+1 <= len(dkBody) {
			firstSentence = strings.TrimSpace(dkBody[:idx+1])
		}
		candidate := snippet
		if snippet != "" && !strings.HasSuffix(snippet, ".") && !strings.HasSuffix(snippet, "!") && !strings.HasSuffix(snippet, "?") {
			candidate += ". " + firstSentence
		} else if snippet != "" {
			candidate += " " + firstSentence
		} else {
			candidate = firstSentence
		}
		if utf8.RuneCountInString(candidate) <= 256 {
			snippet = candidate
		}
	}

	snippet = strings.ReplaceAll(snippet, "**", "")
	snippet = strings.ReplaceAll(snippet, "*", "")
	snippet = strings.TrimSpace(snippet)

	runes := []rune(snippet)
	if len(runes) > 256 {
		snippet = strings.TrimSpace(string(runes[:253])) + "..."
	}
	return snippet
}

