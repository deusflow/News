package scraper

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/PuerkitoBio/goquery"
)

// userAgents is a pool of modern desktop User-Agent strings.
// Rotated randomly on every request to avoid hardcoded version drift.
var userAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36",
}

// RandomUserAgent returns a random User-Agent from the pool.
func RandomUserAgent() string {
	return userAgents[rand.IntN(len(userAgents))]
}

// ArticleContent is full article content
type ArticleContent struct {
	Title         string
	Content       string
	URL           string
	ImageURL      string
	IsPaywalled   bool
	PaywallReason string
}

// scraperHTTPClient is shared across all scrape requests to reuse connections.
var scraperHTTPClient = &http.Client{Timeout: 15 * time.Second}

// ExtractFullArticle gets full text and og:image of article by URL.
// Uses a single HTTP request — image extraction reuses the same parsed document.
func ExtractFullArticle(ctx context.Context, articleURL string) (*ArticleContent, error) {

	req, err := http.NewRequestWithContext(ctx, "GET", articleURL, nil)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %v", err)
	}
	req.Header.Set("User-Agent", RandomUserAgent())

	resp, err := scraperHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error loading page: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP error: %d", resp.StatusCode)
	}

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error parsing HTML: %v", err)
	}

	// Extract image and paywall DOM markers BEFORE extractContentBySource strips elements from doc.
	imgURL := extractImageFromDoc(doc, articleURL)
	domPaywalled, domPaywallReason := detectDOMPaywallGate(doc)
	title := extractTitle(doc)
	content := extractContentBySource(doc, articleURL)

	if content == "" {
		if domPaywalled {
			return &ArticleContent{
				Title:         title,
				URL:           articleURL,
				ImageURL:      imgURL,
				IsPaywalled:   true,
				PaywallReason: domPaywallReason,
			}, nil
		}
		return nil, fmt.Errorf("can't get content")
	}

	isPaywalled, paywallReason := IsPaywalledOrStub(content, articleURL)
	if !isPaywalled && domPaywalled {
		isPaywalled = true
		paywallReason = domPaywallReason
	}

	return &ArticleContent{
		Title:         title,
		Content:       content,
		URL:           articleURL,
		ImageURL:      imgURL,
		IsPaywalled:   isPaywalled,
		PaywallReason: paywallReason,
	}, nil
}

// extractContentBySource gets content by news site.
// DR uses its explicit selectors first and falls back to Readability if DR changes its DOM classes.
func extractContentBySource(doc *goquery.Document, rawURL string) string {
	var content string

	switch {
	case strings.Contains(rawURL, "dr.dk"):
		content = extractDRContent(doc)
		if strings.TrimSpace(content) == "" {
			content = extractGenericContentWithURL(doc, rawURL)
		}
	default:
		content = extractGenericContentWithURL(doc, rawURL)
	}

	return cleanContent(content)
}

// extractDRContent extracts paragraphs using DR.dk's known article selectors.
// Returns "" if DR changes layout so the caller falls back to Readability.
func extractDRContent(doc *goquery.Document) string {
	var paragraphs []string

	selectors := []string{
		"article .dre-article-body p",
		".dre-article-body p",
		"article[data-article-id] p",
		".article-content p",
		"main article p",
	}

	for _, selector := range selectors {
		paragraphCount := 0
		doc.Find(selector).Each(func(i int, s *goquery.Selection) {
			if paragraphCount >= 15 {
				return
			}
			text := strings.TrimSpace(s.Text())
			if text == "" || len(text) < 30 || isNavigationOrOtherArticle(text) {
				return
			}
			paragraphs = append(paragraphs, text)
			paragraphCount++
		})

		if len(paragraphs) >= 2 {
			return strings.Join(paragraphs, "\n\n")
		}
		paragraphs = paragraphs[:0]
	}

	return ""
}

// isNavigationOrOtherArticle проверяет, является ли текст навигацией или частью другой статьи
// isNavigationOrOtherArticle returns true for UI/navigation fragments that
// should be skipped during content extraction.
//
// IMPORTANT: this function must NOT filter by topic or subject matter.
// "Does this paragraph contain news about Putin?" is NOT a navigation question.
// Topic/subject filtering belongs exclusively in keywords/scoring (config/keywords.yaml).
// Putting topic filters here silently drops content from articles that happen to
// mention those names — even when the article is primarily about Denmark.
// detectDOMPaywallGate checks for explicit paywall/login gate elements inside the primary article DOM.
// Must run before extractGenericContent removes banner/form nodes from the document.
func detectDOMPaywallGate(doc *goquery.Document) (bool, string) {
	if doc == nil {
		return false, ""
	}
	scope := doc.Find("article").First()
	if scope.Length() == 0 {
		scope = doc.Selection
	}
	gateSelectors := []string{
		".pw-subscribe-button",
		".paywall-gate",
		"[data-paywall='true']",
		"[data-paywall='hard']",
		"form.openid-connect-login-form",
	}
	for _, sel := range gateSelectors {
		if scope.Find(sel).Length() > 0 {
			return true, fmt.Sprintf("dom paywall gate %s", sel)
		}
	}
	return false, ""
}

func isNavigationOrOtherArticle(text string) bool {
	lowerText := strings.ToLower(text)

	// Raw HTML/AlpineJS template fragments occasionally leak into <p> tags on misformatted pages.
	if strings.Contains(lowerText, "x-cloak") || strings.Contains(lowerText, `class="`) {
		return true
	}

	navIndicators := []string{
		"læs også", "se også", "følg os", "følg dr", "følg tv", "følg nyheder",
		"cookiepolitik", "cookieindstillinger", "gdpr",
		"privatlivspolitik", "nyhedsbrev",
		"log ind", "opret bruger", "opret profil", "opret konto", "opret abonnement",
		"del artikel", "del artiklen", "print artikel", "print artiklen",
		"reklame", "annonce:", "sponsoreret indhold", "sponseret indhold",
		"sidst opdateret", "senest opdateret",
		"redigeret af", "publiceret:", "dr nyheder følger",
		"din browser understøtter ikke",
		"ikke muligt at afspille",
		"vil du lytte med",
		"allerede abonnent",
		"prøv information gratis",
		"vi tager ansvar for indholdet",
		"tilmeldt pressenævnet",
		"pressenævnet",
		"administrerende direktør",
		"ansvarshavende chefredaktør",
		"beskyttet efter lov om ophavsret",
		"tekst- og datamining",
		"forbeholder sig alle rettigheder",
		"cvr nr.",
		"bestil abonnement",
		"nulstil adgangskode",
	}

	for _, indicator := range navIndicators {
		if strings.Contains(lowerText, indicator) {
			return true
		}
	}

	return false
}

// extractGenericContent parses any article page using Mozilla Readability
// (with pre-stripped boilerplate and a tight semantic container fallback).
func extractGenericContent(doc *goquery.Document) string {
	return extractGenericContentWithURL(doc, "")
}

func extractGenericContentWithURL(doc *goquery.Document, pageURL string) string {
	if doc == nil {
		return ""
	}

	stripNonContentNodes(doc)

	if text := extractWithReadability(doc, pageURL); text != "" {
		return text
	}

	return extractFallbackFromContainers(doc)
}

// stripNonContentNodes removes layout chrome, paywall widgets, and secondary infinite-scroll
// <article> cards when the page has a primary <article> containing an <h1>.
func stripNonContentNodes(doc *goquery.Document) {
	doc.Find("script, style, noscript, template, form, footer, .footer, .site-footer, .prose-footer, [role='contentinfo'], nav, aside, .sidebar, .cookie-banner, .paywall-banner, .pw-subscribe-button, .advertisement").Remove()

	articles := doc.Find("article")
	if articles.Length() > 1 {
		hasPrimaryH1 := false
		articles.EachWithBreak(func(_ int, a *goquery.Selection) bool {
			if a.Find("h1").Length() > 0 {
				hasPrimaryH1 = true
				return false
			}
			return true
		})
		if hasPrimaryH1 {
			articles.Each(func(_ int, a *goquery.Selection) {
				if a.Find("h1").Length() == 0 {
					a.Remove()
				}
			})
		}
	}
}

func extractWithReadability(doc *goquery.Document, pageURL string) string {
	if len(doc.Nodes) == 0 {
		return ""
	}

	var parsedURL *url.URL
	if strings.TrimSpace(pageURL) != "" {
		if u, err := url.Parse(pageURL); err == nil {
			parsedURL = u
		}
	}

	parser := readability.NewParser()
	parser.CharThresholds = 120

	article, err := parser.ParseDocument(doc.Nodes[0], parsedURL)
	if err != nil || article.Node == nil {
		return ""
	}

	var buf bytes.Buffer
	if err := article.RenderText(&buf); err != nil {
		return ""
	}

	lines := strings.Split(buf.String(), "\n")
	return filterArticleParagraphs(lines, 40, 8500)
}

func extractFallbackFromContainers(doc *goquery.Document) string {
	for _, sel := range []string{"[itemprop='articleBody']", "article", "main"} {
		container := doc.Find(sel).First()
		if container.Length() == 0 {
			continue
		}
		var rawLines []string
		container.Find("p").Each(func(_ int, p *goquery.Selection) {
			rawLines = append(rawLines, p.Text())
		})
		if out := filterArticleParagraphs(rawLines, 40, 8500); out != "" {
			return out
		}
	}
	return ""
}

func filterArticleParagraphs(rawLines []string, maxParagraphs, maxChars int) string {
	const minParagraphLen = 40

	paragraphs := make([]string, 0, min(len(rawLines), maxParagraphs))
	seen := make(map[string]struct{})
	currentChars := 0

	for _, raw := range rawLines {
		text := strings.TrimSpace(raw)
		if len(text) < minParagraphLen || isNavigationOrOtherArticle(text) {
			continue
		}

		letters := 0
		for _, r := range text {
			if unicode.IsLetter(r) {
				letters++
			}
		}
		if letters < 20 {
			continue
		}

		key := strings.ToLower(text)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		if len(paragraphs) >= maxParagraphs || currentChars+len(text) > maxChars {
			break
		}

		paragraphs = append(paragraphs, text)
		currentChars += len(text) + 2
	}

	return strings.Join(paragraphs, "\n\n")
}

// extractTitle gets article title
func extractTitle(doc *goquery.Document) string {
	// Try different selectors for title
	selectors := []string{
		"h1",
		"title",
		".article-title",
		".headline",
		".entry-title",
	}

	for _, selector := range selectors {
		title := doc.Find(selector).First().Text()
		title = strings.TrimSpace(title)
		if title != "" {
			return title
		}
	}

	return ""
}

// cleanContent cleans and normalizes text with better formatting
func cleanContent(content string) string {
	if content == "" {
		return ""
	}

	// Note: goquery.Selection.Text() already strips all HTML tags,
	// so no need to process <br>, <p>, etc. - they don't exist here.
	// The paragraph structure (\n\n) is already added by extract functions.

	content = strings.TrimSpace(content)

	// Remove junk phrases from all sources
	junkPhrases := []string{
		"På Ekstra Bladet lægger vi stor vægt på at have en tæt dialog med jer læsere",
		"Jeres input er guld værd, og mange historier ville ikke kunne lade sig gøre uden jeres tip",
		"Men selv om vi også har tradition for at turde, når andre tier, værner vi om en sober og konstruktiv tone",
		"Ekstra Bladet og evt. politianmeldt",
		"DR Nyheder følger Danmarks Radio",
		"Følg med på dr.dk",
		"Læs også:", "Se også:", "Hør mere:", "Video:",
		"Læs mere på", "Klik her for at", "Følg os på",
		"Del artiklen", "Print artiklen", "Send til en ven", "Gem artiklen",
		"Cookie", "GDPR", "Privatlivspolitik", "Abonnement",
		"Tilmeld dig nyhedsbrevet", "Log ind", "Opret bruger",
	}

	for _, phrase := range junkPhrases {
		content = strings.ReplaceAll(content, phrase, "")
	}

	// Format paragraphs
	lines := strings.Split(content, "\n")
	var cleanLines []string
	var currentParagraph strings.Builder

	for _, line := range lines {
		line = strings.TrimSpace(line)

		// Skip empty and very short lines
		if len(line) < 8 {
			if currentParagraph.Len() > 0 {
				paragraph := strings.TrimSpace(currentParagraph.String())
				if len(paragraph) > 30 {
					cleanLines = append(cleanLines, paragraph)
				}
				currentParagraph.Reset()
			}
			continue
		}

		// Check for junk lines
		lower := strings.ToLower(line)
		isJunk := false
		junkIndicators := []string{
			"cookiepolitik", "cookieindstillinger", "gdpr", "reklame", "annonce:", "læs mere på",
			"klik her", "følg os", "del artikel", "print artikel", "gem artikel",
		}

		for _, indicator := range junkIndicators {
			if strings.Contains(lower, indicator) {
				isJunk = true
				break
			}
		}

		if isJunk {
			continue
		}

		// Make sentences into paragraphs (handling trailing Danish/standard quotes and colons)
		trimmedEnd := strings.TrimRight(line, "»«\"'”’)")
		if strings.HasSuffix(trimmedEnd, ".") || strings.HasSuffix(trimmedEnd, "!") || strings.HasSuffix(trimmedEnd, "?") || strings.HasSuffix(trimmedEnd, ":") {
			if currentParagraph.Len() > 0 {
				currentParagraph.WriteString(" ")
			}
			currentParagraph.WriteString(line)

			paragraph := strings.TrimSpace(currentParagraph.String())
			if len(paragraph) > 30 {
				cleanLines = append(cleanLines, paragraph)
			}
			currentParagraph.Reset()
		} else {
			if currentParagraph.Len() > 0 {
				currentParagraph.WriteString(" ")
			}
			currentParagraph.WriteString(line)
		}
	}

	// Save last paragraph
	if currentParagraph.Len() > 0 {
		paragraph := strings.TrimSpace(currentParagraph.String())
		if len(paragraph) > 30 {
			cleanLines = append(cleanLines, paragraph)
		}
	}

	// Join paragraphs
	resultText := strings.Join(cleanLines, "\n\n")

	// Final clean
	for strings.Contains(resultText, "  ") {
		resultText = strings.ReplaceAll(resultText, "  ", " ")
	}
	for strings.Contains(resultText, "\n\n\n") {
		resultText = strings.ReplaceAll(resultText, "\n\n\n", "\n\n")
	}

	resultText = strings.TrimSpace(resultText)

	// Limit length, keep full paragraphs
	if len(resultText) > 8500 {
		paragraphs := strings.Split(resultText, "\n\n")
		var selectedParagraphs []string
		totalLength := 0

		for _, paragraph := range paragraphs {
			if totalLength+len(paragraph) < 8000 {
				selectedParagraphs = append(selectedParagraphs, paragraph)
				totalLength += len(paragraph) + 2
			} else {
				break
			}
		}

		if len(selectedParagraphs) > 0 {
			resultText = strings.Join(selectedParagraphs, "\n\n")
		}
	}

	return resultText
}

// extractImageFromDoc extracts the best representative image URL from an
// already-parsed goquery document. Called by ExtractFullArticle so we never
// make a second HTTP request just for the image.
func extractImageFromDoc(doc *goquery.Document, pageURL string) string {
	resolve := func(src string) string {
		src = strings.TrimSpace(src)
		if src == "" {
			return ""
		}
		u, err := url.Parse(src)
		if err != nil {
			return ""
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			return src
		}
		base, err := url.Parse(pageURL)
		if err != nil {
			return src
		}
		return base.ResolveReference(u).String()
	}

	// Priority 1: og:image variants
	for _, attr := range []string{
		`meta[property="og:image"]`,
		`meta[property="og:image:url"]`,
		`meta[property="og:image:secure_url"]`,
	} {
		if v, ok := doc.Find(attr).Attr("content"); ok {
			if img := resolve(v); strings.HasPrefix(img, "http") {
				return img
			}
		}
	}

	// Priority 2: twitter:image
	if v, ok := doc.Find(`meta[name="twitter:image"], meta[name="twitter:image:src"]`).Attr("content"); ok {
		if img := resolve(v); strings.HasPrefix(img, "http") {
			return img
		}
	}

	// Priority 3: link rel=image_src
	if v, ok := doc.Find(`link[rel="image_src"]`).Attr("href"); ok {
		if img := resolve(v); strings.HasPrefix(img, "http") {
			return img
		}
	}

	// Fallback: first <img> in article/main
	for _, sel := range []string{"article img", "main img", "img"} {
		n := doc.Find(sel).First()
		if n == nil || n.Length() == 0 {
			continue
		}
		if v, ok := n.Attr("srcset"); ok {
			if img := resolve(pickLargestFromSrcset(v)); strings.HasPrefix(img, "http") && isLikelyImage(img) {
				return img
			}
		}
		if v, ok := n.Attr("data-src"); ok {
			if img := resolve(v); strings.HasPrefix(img, "http") && isLikelyImage(img) {
				return img
			}
		}
		if v, ok := n.Attr("src"); ok {
			if img := resolve(v); strings.HasPrefix(img, "http") && isLikelyImage(img) {
				return img
			}
		}
	}

	return ""
}

func isLikelyImage(u string) bool {
	u = strings.ToLower(strings.TrimSpace(u))
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "data:") || strings.HasSuffix(u, ".svg") {
		return false
	}
	if strings.HasSuffix(u, ".jpg") || strings.HasSuffix(u, ".jpeg") || strings.HasSuffix(u, ".png") || strings.HasSuffix(u, ".webp") || strings.HasSuffix(u, ".gif") {
		return true
	}
	// Allow URLs without extension but with common patterns (more permissive)
	if strings.Contains(u, "/images/") || strings.Contains(u, "cdn") || strings.Contains(u, "image") || strings.Contains(u, "_next/image") {
		return true
	}
	return false
}

// pickLargestFromSrcset parses a srcset attribute and returns the URL with the largest width descriptor
func pickLargestFromSrcset(srcset string) string {
	bestURL := ""
	bestW := -1
	parts := strings.Split(srcset, ",")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		// pattern: URL [<width>w]
		fields := strings.Fields(p)
		if len(fields) == 0 {
			continue
		}
		urlPart := fields[0]
		w := 0
		if len(fields) > 1 {
			last := fields[1]
			last = strings.TrimSpace(last)
			if strings.HasSuffix(last, "w") {
				if n, err := strconv.Atoi(strings.TrimSuffix(last, "w")); err == nil {
					w = n
				}
			}
		}
		if w > bestW {
			bestW = w
			bestURL = urlPart
		}
	}
	return strings.TrimSpace(bestURL)
}
