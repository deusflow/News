package pages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deusflow/News/internal/storage"
	"gopkg.in/yaml.v3"
)

func TestRenderMarkdown_SafeYAMLWithQuotesColonsAndNewlines(t *testing.T) {
	pub := time.Date(2026, 12, 20, 8, 15, 0, 0, time.UTC)
	item := storage.NewsArchive{
		ID:               42,
		Slug:             "nyborg-ai-forbud-20261220",
		Title:            "Efter brøler: \"AI\" & 'kopi'\nforbudt i Nyborg",
		SummaryUkrainian: "Комуна Нюборг заборонила ШІ у соціальних справах.",
		SummaryDanish:    "Nyborg Kommune forbyder AI i socialsager.",
		TLDR:             "Важливо: \"Нюборг\"\nзупиняє Copilot",
		FunFact:          "У Данії 98 комун.",
		SourceURL:        "https://www.dr.dk/nyheder/test\n",
		SourceName:       "DR\tNyheder",
		Category:         "education",
		Tags:             []string{"школи", "ai: правило"},
		Mood:             "positive",
		PublishedAt:      pub,
	}

	md, err := RenderMarkdown(item, item.Slug, pub)
	if err != nil {
		t.Fatalf("RenderMarkdown() error = %v", err)
	}

	parts := strings.SplitN(md, "---\n", 3)
	if len(parts) < 3 {
		t.Fatalf("expected YAML front matter delimiters, got:\n%s", md)
	}

	var parsed frontMatter
	if err := yaml.Unmarshal([]byte(parts[1]), &parsed); err != nil {
		t.Fatalf("generated front matter is invalid YAML: %v\nYAML:\n%s", err, parts[1])
	}

	if parsed.Title != `Efter brøler: "AI" & 'kopi' forbudt i Nyborg` {
		t.Errorf("Title = %q", parsed.Title)
	}
	if parsed.TLDR != `Важливо: "Нюборг" зупиняє Copilot` {
		t.Errorf("TLDR = %q", parsed.TLDR)
	}
	if parsed.SourceName != "DR Nyheder" {
		t.Errorf("SourceName = %q", parsed.SourceName)
	}
	if parsed.Image != categoryPlaceholders["education"] {
		t.Errorf("expected education placeholder image, got %q", parsed.Image)
	}
	if len(parsed.Tags) != 2 || parsed.Tags[1] != "ai: правило" {
		t.Errorf("Tags = %v", parsed.Tags)
	}
	if !strings.Contains(parts[2], "## 🇺🇦 Українською") || !strings.Contains(parts[2], "## 🇩🇰 På dansk") {
		t.Errorf("expected bilingual sections in markdown body")
	}
	if !strings.Contains(parts[2], "💡 **Цікавий факт:** У Данії 98 комун.") {
		t.Errorf("expected fun fact in markdown body")
	}
}

func TestGenerateMarkdownFiles_DeduplicatesBaseSlugAndWritesIndex(t *testing.T) {
	dir := t.TempDir()
	pub := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

	items := []storage.NewsArchive{
		{
			ID:               1,
			Slug:             "nyborg-skole-20261220",
			Title:            "Ny skole i Nyborg",
			SummaryUkrainian: "Нова школа",
			SummaryDanish:    "Ny skole",
			PublishedAt:      pub,
		},
		{
			ID:               2,
			Slug:             "nyborg-skole-20261219",
			Title:            "Ny skole i Nyborg (gammel)",
			SummaryUkrainian: "Старий дубль",
			SummaryDanish:    "Gammel",
			PublishedAt:      pub.Add(-24 * time.Hour),
		},
		{
			ID:               3,
			Slug:             "../../bad/slug\n",
			Title:            "Fallback title",
			TitleUkrainian:   "Укр заголовок",
			SummaryUkrainian: "",
			SummaryDanish:    "",
			PublishedAt:      pub,
		},
	}

	written, skipped, err := GenerateMarkdownFiles(items, dir)
	if err != nil {
		t.Fatalf("GenerateMarkdownFiles() error = %v", err)
	}
	if written != 2 || skipped != 1 {
		t.Fatalf("written=%d skipped=%d, want written=2 skipped=1", written, skipped)
	}

	if _, err := os.Stat(filepath.Join(dir, "2026-12-20-nyborg-skole-20261220.md")); err != nil {
		t.Errorf("expected primary post file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-12-20-bad-slug.md")); err != nil {
		t.Errorf("expected sanitized slug file inside dir: %v", err)
	}
	indexBytes, err := os.ReadFile(filepath.Join(dir, "_index.md"))
	if err != nil || !strings.Contains(string(indexBytes), "Архів новин") {
		t.Errorf("expected _index.md with Архів новин, got %q err=%v", string(indexBytes), err)
	}
}

func TestGenerateMarkdownFiles_EmptyWritesPlaceholderIndex(t *testing.T) {
	dir := t.TempDir()
	written, skipped, err := GenerateMarkdownFiles(nil, dir)
	if err != nil {
		t.Fatalf("GenerateMarkdownFiles(nil) error = %v", err)
	}
	if written != 0 || skipped != 0 {
		t.Fatalf("expected 0 written/skipped, got %d/%d", written, skipped)
	}
	indexBytes, err := os.ReadFile(filepath.Join(dir, "_index.md"))
	if err != nil || !strings.Contains(string(indexBytes), "Новини") {
		t.Errorf("expected placeholder _index.md, got %q err=%v", string(indexBytes), err)
	}
}
