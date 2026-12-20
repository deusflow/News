// Package pages generates Hugo markdown files from Supabase news archive records.
package pages

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/deusflow/News/internal/logger"
	"github.com/deusflow/News/internal/storage"
	"gopkg.in/yaml.v3"
)

const DefaultOutputDir = "website/content/posts"

var baseSlugDateSuffix = regexp.MustCompile(`-[0-9]{8}$`)

var categoryPlaceholders = map[string]string{
	"politics":  "https://images.unsplash.com/photo-1529107386315-e1a2ed48a620?w=1600&h=900&fit=crop",
	"economy":   "https://images.unsplash.com/photo-1611974789855-9c2a0a7236a3?w=1600&h=900&fit=crop",
	"visas":     "https://images.unsplash.com/photo-1555848962-6e79363ec58f?w=1600&h=900&fit=crop",
	"work":      "https://images.unsplash.com/photo-1521737604893-d14cc237f11d?w=1600&h=900&fit=crop",
	"money":     "https://images.unsplash.com/photo-1580519542036-ed47f3e42214?w=1600&h=900&fit=crop",
	"society":   "https://images.unsplash.com/photo-1517486808906-6ca8b3f04846?w=1600&h=900&fit=crop",
	"culture":   "https://images.unsplash.com/photo-1517486808906-6ca8b3f04846?w=1600&h=900&fit=crop",
	"war":       "https://images.unsplash.com/photo-1503460867056-11f421f57ec0?w=1600&h=900&fit=crop",
	"local":     "https://images.unsplash.com/photo-1513622470522-26c308a371e5?w=1600&h=900&fit=crop",
	"education": "https://images.unsplash.com/photo-1523050854058-8df90110c9f1?w=1600&h=900&fit=crop",
	"crime":     "https://images.unsplash.com/photo-1589829085413-56de8ae18c73?w=1600&h=900&fit=crop",
	"tech":      "https://images.unsplash.com/photo-1518770660439-4636190af475?w=1600&h=900&fit=crop",
	"family":    "https://images.unsplash.com/photo-1511895426328-dc8714191300?w=1600&h=900&fit=crop",
	"lifestyle": "https://images.unsplash.com/photo-1514933651103-005eec06c04b?w=1600&h=900&fit=crop",
	"sport":     "https://images.unsplash.com/photo-1461896836934-ffe607ba8211?w=1600&h=900&fit=crop",
	"eu":        "https://images.unsplash.com/photo-1555909241-1555776d6537?w=1600&h=900&fit=crop",
	"ukraine":   "https://images.unsplash.com/photo-1513622470522-26c308a371e5?w=1600&h=900&fit=crop",
}

const defaultPlaceholderImage = "https://images.unsplash.com/photo-1513622470522-26c308a371e5?w=1600&h=900&fit=crop"

type frontMatter struct {
	Title      string   `yaml:"title"`
	Date       string   `yaml:"date"`
	Draft      bool     `yaml:"draft"`
	Categories []string `yaml:"categories"`
	Tags       []string `yaml:"tags,omitempty"`
	Image      string   `yaml:"image"`
	SourceURL  string   `yaml:"source_url"`
	SourceName string   `yaml:"source_name"`
	TLDR       string   `yaml:"tldr"`
	Mood       string   `yaml:"mood"`
	Slug       string   `yaml:"slug"`
}

// Run fetches active news from Supabase and writes Hugo markdown files to outputDir.
func Run(ctx context.Context, supabaseURL, serviceKey, outputDir string) error {
	if strings.TrimSpace(supabaseURL) == "" || strings.TrimSpace(serviceKey) == "" {
		return fmt.Errorf("SUPABASE_URL and SUPABASE_SERVICE_KEY are required for pages mode")
	}
	if strings.TrimSpace(outputDir) == "" {
		outputDir = DefaultOutputDir
	}

	client, err := storage.NewSupabaseClient(supabaseURL, serviceKey)
	if err != nil {
		return err
	}

	logger.Info("Fetching active news from Supabase for site generation...")
	items, err := client.GetAllActiveNews(ctx)
	if err != nil {
		return err
	}
	logger.Info("Fetched active news items", "count", len(items))

	written, skipped, err := GenerateMarkdownFiles(items, outputDir)
	if err != nil {
		return err
	}
	logger.Info("Hugo markdown generation complete",
		"output_dir", outputDir,
		"written", written,
		"skipped_duplicates", skipped)
	return nil
}

// GenerateMarkdownFiles writes Hugo post markdown files and _index.md into outputDir.
func GenerateMarkdownFiles(items []storage.NewsArchive, outputDir string) (written int, skipped int, err error) {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return 0, 0, fmt.Errorf("create output directory %s: %w", outputDir, err)
	}

	if len(items) == 0 {
		if err := writeIndexPage(outputDir, "Новини"); err != nil {
			return 0, 0, err
		}
		return 0, 0, nil
	}

	existingNames, err := listExistingMarkdownFiles(outputDir)
	if err != nil {
		return 0, 0, err
	}

	for _, item := range items {
		slug := sanitizeSlug(item.Slug, item.ID)
		baseSlug := baseSlugDateSuffix.ReplaceAllString(slug, "")

		if hasMatchingSlug(existingNames, baseSlug) {
			skipped++
			continue
		}

		pubTime := item.PublishedAt
		if pubTime.IsZero() {
			pubTime = item.CreatedAt
		}
		if pubTime.IsZero() {
			pubTime = time.Now().UTC()
		}

		filename := fmt.Sprintf("%s-%s.md", pubTime.Format("2006-01-02"), slug)
		if existingNames[filename] {
			skipped++
			continue
		}

		content, err := RenderMarkdown(item, slug, pubTime)
		if err != nil {
			return written, skipped, fmt.Errorf("render markdown for %q: %w", slug, err)
		}

		dest := filepath.Join(outputDir, filename)
		if err := os.WriteFile(dest, []byte(content), 0o644); err != nil {
			return written, skipped, fmt.Errorf("write %s: %w", dest, err)
		}

		existingNames[filename] = true
		written++
	}

	if err := writeIndexPage(outputDir, "Архів новин"); err != nil {
		return written, skipped, err
	}
	return written, skipped, nil
}

// RenderMarkdown formats a single Supabase NewsArchive item as Hugo markdown with safe YAML front matter.
func RenderMarkdown(item storage.NewsArchive, slug string, pubTime time.Time) (string, error) {
	title := collapseWhitespace(item.Title)
	if title == "" {
		title = collapseWhitespace(item.TitleUkrainian)
	}
	category := collapseWhitespace(item.Category)
	if category == "" {
		category = "News"
	}
	mood := collapseWhitespace(item.Mood)
	if mood == "" {
		mood = "neutral"
	}
	imageURL := stripControlChars(item.ImageURL)
	if imageURL == "" {
		imageURL = PlaceholderImage(category)
	}

	var cleanTags []string
	for _, t := range item.Tags {
		if trimmed := collapseWhitespace(t); trimmed != "" {
			cleanTags = append(cleanTags, trimmed)
		}
	}

	fm := frontMatter{
		Title:      title,
		Date:       pubTime.Format(time.RFC3339),
		Draft:      false,
		Categories: []string{category},
		Tags:       cleanTags,
		Image:      imageURL,
		SourceURL:  stripControlChars(item.SourceURL),
		SourceName: collapseWhitespace(item.SourceName),
		TLDR:       collapseWhitespace(item.TLDR),
		Mood:       mood,
		Slug:       slug,
	}

	yamlBytes, err := yaml.Marshal(fm)
	if err != nil {
		return "", err
	}

	summaryUK := strings.TrimSpace(item.SummaryUkrainian)
	if summaryUK == "" {
		summaryUK = "*Переклад очікується*"
	}
	summaryDA := strings.TrimSpace(item.SummaryDanish)
	if summaryDA == "" {
		summaryDA = "*Oversættelse kommer snart*"
	}

	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(yamlBytes)
	buf.WriteString("---\n\n")
	buf.WriteString("## 🇺🇦 Українською\n\n")
	buf.WriteString(summaryUK)
	buf.WriteString("\n\n")
	buf.WriteString("## 🇩🇰 På dansk\n\n")
	buf.WriteString(summaryDA)
	buf.WriteString("\n")

	if funFact := strings.TrimSpace(item.FunFact); funFact != "" {
		buf.WriteString("\n---\n\n")
		buf.WriteString("💡 **Цікавий факт:** ")
		buf.WriteString(funFact)
		buf.WriteString("\n")
	}

	return buf.String(), nil
}

// PlaceholderImage returns a category-appropriate Unsplash image URL when an article lacks an image.
func PlaceholderImage(category string) string {
	if url, ok := categoryPlaceholders[strings.ToLower(strings.TrimSpace(category))]; ok {
		return url
	}
	return defaultPlaceholderImage
}

func writeIndexPage(outputDir, title string) error {
	yamlBytes, err := yaml.Marshal(struct {
		Title string `yaml:"title"`
	}{Title: title})
	if err != nil {
		return err
	}
	content := "---\n" + string(yamlBytes) + "---\n"
	return os.WriteFile(filepath.Join(outputDir, "_index.md"), []byte(content), 0o644)
}

func listExistingMarkdownFiles(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".md") && name != "_index.md" {
			names[name] = true
		}
	}
	return names, nil
}

func hasMatchingSlug(existingNames map[string]bool, baseSlug string) bool {
	if baseSlug == "" {
		return false
	}
	for name := range existingNames {
		if strings.Contains(name, baseSlug) {
			return true
		}
	}
	return false
}

func sanitizeSlug(raw string, fallbackID int) string {
	s := strings.Map(func(r rune) rune {
		switch r {
		case '\r', '\n', '\t', '/', '\\':
			return '-'
		default:
			return r
		}
	}, raw)
	s = strings.Trim(strings.TrimSpace(s), "-.")
	if s == "" || s == "." || s == ".." {
		if fallbackID > 0 {
			return fmt.Sprintf("news-%d", fallbackID)
		}
		return "news-item"
	}
	return s
}

func stripControlChars(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "", "\t", "").Replace(s))
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
