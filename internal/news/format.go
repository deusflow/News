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

// ──────────────────────────────────────────────────────────────────────
// FormatNewsWithImage — длинный пост без фото (лимит 4096 символов).
// Используется когда фото нет или текст не влезает в caption.
//
// Формат:
//
//	💻 ТЕХНОЛОГІЇ
//	🏙️ VIBORG
//	🇺🇦 ВАЖЛИВО ДЛЯ УКРАЇНЦІВ
//
//	💬 TLDR-заголовок на украинском
//
//	🇩🇰 Заголовок на датском.
//	Текст новости 2-4 предложения.
//
//	🇺🇦 Заголовок на украинском.
//	Текст новости 2-4 предложения.
//
//	#тег1 #тег2 #тег3
//
//	━━━━━━━━━━━━━━━
//	💡 Цікавий факт
//
// Ссылка "🔗 Читати оригінал" вынесена в inline-кнопку (app.go),
// поэтому в тексте её нет.
// ──────────────────────────────────────────────────────────────────────
func FormatNewsWithImage(n News) string {
	n.TLDR = sanitizeAIField(n.TLDR)
	n.FunFact = sanitizeAIField(n.FunFact)
	n.WhyItMatters = sanitizeAIField(n.WhyItMatters)
	n.SummaryDanish = sanitizeAIField(n.SummaryDanish)
	n.SummaryUkrainian = sanitizeAIField(n.SummaryUkrainian)

	var b strings.Builder

	// 1. Тема
	b.WriteString(formatHeader(n))
	b.WriteString("\n\n")

	// 2. TLDR-заголовок
	if tldr := strings.TrimSpace(n.TLDR); tldr != "" {
		b.WriteString("💬 <b>")
		b.WriteString(tldr)
		b.WriteString("</b>\n\n")
	}

	// 3. Датская версия: заголовок + body
	dkRawTitle := strings.TrimSpace(n.TitleDanish)
	if dkRawTitle == "" {
		dkRawTitle = strings.TrimSpace(n.Title)
	}
	dkTitle := sanitizeAIField(dkRawTitle)
	b.WriteString("🇩🇰 <b>")
	b.WriteString(dkTitle)
	b.WriteString("</b>")
	if dk := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(n.SummaryDanish, dkTitle))); dk != "" {
		b.WriteString("\n")
		b.WriteString(dk)
	}
	b.WriteString("\n\n")

	// 4. Украинская версия: заголовок + body
	ukRawTitle := strings.TrimSpace(n.TitleUkrainian)
	if ukRawTitle == "" {
		ukRawTitle = strings.TrimSpace(n.Title)
	}
	ukTitle := sanitizeAIField(ukRawTitle)
	b.WriteString("🇺🇦 <b>")
	b.WriteString(ukTitle)
	b.WriteString("</b>")
	if ua := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(n.SummaryUkrainian, ukTitle))); ua != "" {
		b.WriteString("\n")
		b.WriteString(ua)
	}
	b.WriteString("\n\n")

	// 5 & 7. Почему это важно и Факт (в expandable blockquote)
	if bq := buildExpandableBlockquote(n, n.WhyItMatters, n.FunFact); bq != "" {
		b.WriteString(bq)
		b.WriteString("\n\n")
	}

	// 6. Теги
	if tags := formatTags(n.Tags); tags != "" {
		b.WriteString(tags)
		b.WriteString("\n")
	}

	// 8. YouTube URL (plain text at the end for native Telegram preview)
	if videoURL := ExtractVideoURL(n); videoURL != "" {
		b.WriteString("\n\n")
		b.WriteString(videoURL)
	}

	return b.String()
}

// ──────────────────────────────────────────────────────────────────────
// FormatLongreadTeaser — короткий тізер для фотографії.
// Формат:
// 💻 ТЕХНОЛОГІЇ
//
// 💬 TLDR-заголовок
//
// 👇 Детальний розбір читайте у наступному повідомленні
// ──────────────────────────────────────────────────────────────────────
func FormatLongreadTeaser(n News) string {
	n.TLDR = sanitizeAIField(n.TLDR)

	var b strings.Builder
	b.WriteString(formatHeader(n))
	b.WriteString("\n\n")

	if tldr := strings.TrimSpace(n.TLDR); tldr != "" {
		b.WriteString("💬 <b>")
		b.WriteString(tldr)
		b.WriteString("</b>\n\n")
	}

	b.WriteString("👇 <i>Детальний розбір читайте у наступному повідомленні</i>")

	return b.String()
}

// ──────────────────────────────────────────────────────────────────────
// FormatLongreadBody — повний лонгрід для відповіді (реплаю).
// Формат такий самий як FormatNewsWithImage, але без Header та TLDR,
// щоб уникнути дублювання інформації, яка вже є в тізері.
// ──────────────────────────────────────────────────────────────────────
func FormatLongreadBody(n News) string {
	n.FunFact = sanitizeAIField(n.FunFact)
	n.WhyItMatters = sanitizeAIField(n.WhyItMatters)
	n.SummaryDanish = sanitizeAIField(n.SummaryDanish)
	n.SummaryUkrainian = sanitizeAIField(n.SummaryUkrainian)

	var b strings.Builder

	// 1. Датская версия: заголовок + body
	dkRawTitle := strings.TrimSpace(n.TitleDanish)
	if dkRawTitle == "" {
		dkRawTitle = strings.TrimSpace(n.Title)
	}
	dkTitle := sanitizeAIField(dkRawTitle)
	b.WriteString("🇩🇰 <b>")
	b.WriteString(dkTitle)
	b.WriteString("</b>")
	if dk := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(n.SummaryDanish, dkTitle))); dk != "" {
		b.WriteString("\n")
		b.WriteString(dk)
	}
	b.WriteString("\n\n")

	// 2. Украинская версия: заголовок + body
	ukRawTitle := strings.TrimSpace(n.TitleUkrainian)
	if ukRawTitle == "" {
		ukRawTitle = strings.TrimSpace(n.Title)
	}
	ukTitle := sanitizeAIField(ukRawTitle)
	b.WriteString("🇺🇦 <b>")
	b.WriteString(ukTitle)
	b.WriteString("</b>")
	if ua := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(n.SummaryUkrainian, ukTitle))); ua != "" {
		b.WriteString("\n")
		b.WriteString(ua)
	}
	b.WriteString("\n\n")

	// 3 & 5. Почему это важно и Факт (в expandable blockquote)
	if bq := buildExpandableBlockquote(n, n.WhyItMatters, n.FunFact); bq != "" {
		b.WriteString(bq)
		b.WriteString("\n\n")
	}

	// 4. Теги
	if tags := formatTags(n.Tags); tags != "" {
		b.WriteString(tags)
		b.WriteString("\n")
	}

	// 6. YouTube URL
	if videoURL := ExtractVideoURL(n); videoURL != "" {
		b.WriteString("\n\n")
		b.WriteString(videoURL)
	}

	return b.String()
}

// ──────────────────────────────────────────────────────────────────────
// FormatCaptionForPhoto — подпись под фото (лимит 1024 символа Telegram).
//
// ВАЖНО: эта функция НИКОГДА не обрезает контент.
// Если текст не влезает в maxLen — возвращает "".
// ShouldUsePhoto проверит это и переключится на текстовый режим (4096 лимит),
// где новость будет показана полностью на обоих языках одинаковой длины.
//
// Приоритет при нехватке места:
//  1. Убрать fun_fact
//  2. Убрать теги
//  3. Если core (header+tldr+DK+UA) не влезает — вернуть "" → текстовый режим
//
// ──────────────────────────────────────────────────────────────────────
func buildCaptionCore(n News) string {
	tldr := sanitizeAIField(n.TLDR)
	summaryDanish := sanitizeAIField(n.SummaryDanish)
	summaryUkrainian := sanitizeAIField(n.SummaryUkrainian)

	dkRawTitle := strings.TrimSpace(n.TitleDanish)
	if dkRawTitle == "" {
		dkRawTitle = strings.TrimSpace(n.Title)
	}
	dkTitle := sanitizeAIField(dkRawTitle)

	ukRawTitle := strings.TrimSpace(n.TitleUkrainian)
	if ukRawTitle == "" {
		ukRawTitle = strings.TrimSpace(n.Title)
	}
	ukTitle := sanitizeAIField(ukRawTitle)

	dkBody := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(summaryDanish, dkTitle)))
	uaBody := strings.TrimSpace(normalizeVideoLinksForTelegram(removeTitleFromSummary(summaryUkrainian, ukTitle)))

	var sb strings.Builder
	sb.WriteString(formatHeader(n))
	sb.WriteString("\n\n")
	if tldr != "" {
		sb.WriteString("💬 <b>")
		sb.WriteString(tldr)
		sb.WriteString("</b>\n\n")
	}
	sb.WriteString("🇩🇰 <b>")
	sb.WriteString(dkTitle)
	sb.WriteString("</b>")
	if dkBody != "" {
		sb.WriteString("\n")
		sb.WriteString(dkBody)
	}
	sb.WriteString("\n\n")
	sb.WriteString("🇺🇦 <b>")
	sb.WriteString(ukTitle)
	sb.WriteString("</b>")
	if uaBody != "" {
		sb.WriteString("\n")
		sb.WriteString(uaBody)
	}
	return sb.String()
}

func FormatCaptionForPhoto(n News, maxLen int) string {
	n.TLDR = sanitizeAIField(n.TLDR)
	n.FunFact = sanitizeAIField(n.FunFact)
	n.WhyItMatters = sanitizeAIField(n.WhyItMatters)
	n.SummaryDanish = sanitizeAIField(n.SummaryDanish)
	n.SummaryUkrainian = sanitizeAIField(n.SummaryUkrainian)

	// Telegram API hard limit for photo captions is 1024 characters.
	// Do NOT raise this above 1024 — Telegram will reject the request with 400.
	if maxLen <= 0 || maxLen > 1024 {
		maxLen = 1024
	}

	why := strings.TrimSpace(n.WhyItMatters)
	core := buildCaptionCore(n)

	// If core alone exceeds maxLen — cleanly truncate at sentence boundary and close tags.
	if utf8.RuneCountInString(core) > maxLen {
		return TruncateCaptionHTML(core, maxLen)
	}

	tags := formatTags(n.Tags)
	fact := strings.TrimSpace(n.FunFact)

	assemble := func(w, f, t string) string {
		res := core
		if bq := buildExpandableBlockquote(n, w, f); bq != "" {
			res += "\n\n" + bq
		}
		if t != "" {
			res += "\n\n" + t
		}
		return res
	}

	tryVideo := func(s string) string {
		if videoURL := ExtractVideoURL(n); videoURL != "" {
			withVid := s + "\n\n" + videoURL
			if utf8.RuneCountInString(withVid) <= maxLen {
				return withVid
			}
		}
		return s
	}

	// 1. Try everything (why, fact, tags)
	if fact != "" {
		full := assemble(why, fact, tags)
		if utf8.RuneCountInString(full) <= maxLen {
			return tryVideo(full)
		}
	}

	// 2. Fact didn't fit, try dropping fact (why, tags)
	if tags != "" {
		withTags := assemble(why, "", tags)
		if utf8.RuneCountInString(withTags) <= maxLen {
			return tryVideo(withTags)
		}
	}

	// 3. Tags didn't fit, try dropping tags (why)
	if why != "" {
		withWhy := assemble(why, "", "")
		if utf8.RuneCountInString(withWhy) <= maxLen {
			return tryVideo(withWhy)
		}
	}

	// 4. Why didn't fit, core only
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

