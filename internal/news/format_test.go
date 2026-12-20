package news

import (
	"strings"
	"testing"
)

func TestRemoveTitleFromSummary_UnicodeSafeTrim(t *testing.T) {
	title := "Maersk stopper alle sejladser"
	summary := "Maersk stopper alle sejladser. Ruten lukkes midlertidigt af sikkerhedshensyn."

	got := removeTitleFromSummary(summary, title)
	want := "Ruten lukkes midlertidigt af sikkerhedshensyn."
	if got != want {
		t.Fatalf("unexpected trimmed summary\nwant: %q\n got: %q", want, got)
	}
}

func TestRemoveTitleFromSummary_DoesNotTrimWhenNotPrefix(t *testing.T) {
	title := "IKEA kommer til Randers"
	summary := "Projektet bliver storre end forst antaget."

	got := removeTitleFromSummary(summary, title)
	if got != summary {
		t.Fatalf("expected summary to remain unchanged, got: %q", got)
	}
}

func TestFormatNewsWithImage_IncludesWhyItMatters(t *testing.T) {
	n := News{
		Title:            "Test title",
		TitleUkrainian:   "Тестовий заголовок",
		SummaryDanish:    "Kort dansk tekst.",
		SummaryUkrainian: "Короткий український текст.",
		WhyItMatters:     "Це впливає на умови праці випускників у великих містах.",
		Category:         "society",
	}

	out := FormatNewsWithImage(n)
	if !strings.Contains(out, "Що це означає") && !strings.Contains(out, "Чому це важливо") {
		t.Fatalf("expected why-it-matters block in output, got: %q", out)
	}

	// Test prefix stripping
	n2 := News{
		Title:            "Test title 2",
		TitleUkrainian:   "Тестовий заголовок 2",
		SummaryDanish:    "Kort dansk tekst.",
		SummaryUkrainian: "Короткий український текст.",
		WhyItMatters:     "Що це означає для вас: нові правила діють з 1 липня.",
		Category:         "economy",
	}
	out2 := FormatNewsWithImage(n2)
	if strings.Contains(out2, "Що це означає: Що це означає") {
		t.Fatalf("expected redundant prefix to be stripped, got: %q", out2)
	}
	if !strings.Contains(out2, "нові правила діють з 1 липня") {
		t.Fatalf("expected cleaned why-it-matters text in output, got: %q", out2)
	}
}

func TestSanitizeStartFlag(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"🇸🇪 Новина про Данію", "🇩🇰 Новина про Данію"},
		{"🇳🇴 Новина про Норвегію", "🇩🇰 Новина про Норвегію"},
		{"🇩🇰 Новина про Данію", "🇩🇰 Новина про Данію"},
		{"Сьюзан 🇸🇪 Кронборг", "Сьюзан 🇸🇪 Кронборг"}, // inside string shouldn't be affected
	}

	for _, tt := range tests {
		got := sanitizeAIField(tt.input)
		if got != tt.expected {
			t.Errorf("sanitizeAIField(%q) = %q; expected %q", tt.input, got, tt.expected)
		}
	}
}

func TestTruncateCaptionHTML_ClosesTagsAndRespectsMaxRunes(t *testing.T) {
	input := "<b>Заголовок новини</b>\n\nПерше речення досить довге. <i>Друге речення містить важливі деталі, які ми не хочемо різати посередині слова.</i> Тretie речення вже зайве."
	truncated := TruncateCaptionHTML(input, 60)

	if len([]rune(truncated)) > 60 {
		t.Fatalf("expected truncated string length <= 60 runes, got %d runes: %q", len([]rune(truncated)), truncated)
	}

	// Check that tags are closed
	if strings.Count(truncated, "<b>") != strings.Count(truncated, "</b>") {
		t.Errorf("unbalanced <b> tags: %q", truncated)
	}
	if strings.Count(truncated, "<i>") != strings.Count(truncated, "</i>") {
		t.Errorf("unbalanced <i> tags: %q", truncated)
	}
}

func TestFormatCaptionForPhoto_Enforces1024Limit(t *testing.T) {
	longText := strings.Repeat("Це дуже довгий текст речення, який описує масштабну подію у Данії. ", 30)
	n := News{
		Title:            "Масштабна реформа",
		TitleDanish:      "Omfattende reform i Danmark",
		TitleUkrainian:   "Масштабна реформа в Данії",
		SummaryDanish:    longText,
		SummaryUkrainian: longText,
		WhyItMatters:     "Це суттєво змінить податкову систему та правила ринку праці для всіх жителів.",
		FunFact:          "Данія є однією з країн із найвищим рівнем цифровізації держпослуг.",
		Category:         "society",
		Tags:             []string{"реформа", "данія", "податки"},
	}

	caption := FormatCaptionForPhoto(n, 1024)
	if len([]rune(caption)) > 1024 {
		t.Fatalf("caption exceeds 1024 runes: %d", len([]rune(caption)))
	}
	if caption == "" {
		t.Fatalf("expected non-empty caption fallback from TruncateCaptionHTML")
	}
}

func TestShouldUsePhoto_SwitchesToTextWhenCoreExceedsLimit(t *testing.T) {
	longText := strings.Repeat("Це дуже довгий текст речення, який описує масштабну подію у Данії. ", 30)
	n := News{
		Title:            "Масштабна реформа",
		TitleDanish:      "Omfattende reform i Danmark",
		TitleUkrainian:   "Масштабна реформа в Данії",
		SummaryDanish:    longText,
		SummaryUkrainian: longText,
		ImageURL:         "https://example.com/photo.jpg",
		Category:         "society",
	}

	if ShouldUsePhoto(n, 1024) {
		t.Fatalf("expected ShouldUsePhoto to return false when core text exceeds 1024 runes so story is not cut mid-sentence")
	}

	shortNews := News{
		Title:            "Kort nyhed",
		TitleDanish:      "Kort nyhed i Danmark",
		TitleUkrainian:   "Коротка новина в Данії",
		SummaryDanish:    "Et kort resumé på dansk.",
		SummaryUkrainian: "Короткий опис українською мовою.",
		ImageURL:         "https://example.com/photo.jpg",
		Category:         "society",
	}
	if !ShouldUsePhoto(shortNews, 1024) {
		t.Fatalf("expected ShouldUsePhoto to return true when core text fits within 1024 runes")
	}

	detailedNews := News{
		Title:            "Særlov skulle hjælpe ukrainske Viktoriia, men nu spænder den ben",
		TitleDanish:      "Særlov kan forhindre ukraineres vej til permanent ophold",
		TitleUkrainian:   "Спеціальний закон для українців у Данії може стати перешкодою для постійного проживання",
		SummaryDanish:    "Ukrainere med ophold efter særloven tæller ikke årene med til de krævede otte år for permanent opholdstilladelse. Viktoriia Tisvenko har boet her i næsten fem år, arbejder hos LEGO, har lært dansk og købt hus og opfordrer til at ændre reglerne. Når krigen slutter, skal ukrainere begynde forfra. Ministeren afviser at ændre loven og henviser til almindelige regler. 76 procent ønsker at blive i Danmark.",
		SummaryUkrainian: "Українці, які перебувають у Данії за спеціальним законом, не зараховують роки проживання до необхідних 8 років для отримання постійного дозволу. Вікторія Тісвенко, яка майже 5 років живе, працює в LEGO, вивчила данську та придбала будинок, закликає змінити правила. Після завершення війни українцям доведеться починати відлік заново. Міністр відмовляється змінити закон, пропонуючи переходити на звичайні правила імміграції. За опитуванням, 76% українців хочуть залишитися в Данії навіть після завершення війни.",
		ImageURL:         "https://example.com/photo.jpg",
		Category:         "visas",
	}
	if ShouldUsePhoto(detailedNews, 1024) {
		t.Fatalf("expected ShouldUsePhoto=false for 450-500 char bilingual post so it routes to SendMessageWithPreviewURL without truncation")
	}
	formattedDetailed := FormatNewsWithImage(detailedNews)
	if !strings.Contains(formattedDetailed, "працює в LEGO") || !strings.Contains(formattedDetailed, "76%") {
		t.Fatalf("expected FormatNewsWithImage to preserve full 500-char Ukrainian summary intact, got: %q", formattedDetailed)
	}
}

func TestSanitizeAIField_EscapesHTMLSpecialChars(t *testing.T) {
	n := News{
		Title:            "Mærsk & DSB: <5% stigning > 2%",
		TitleDanish:      "Mærsk & DSB: <5% stigning > 2%",
		TitleUkrainian:   "Mærsk & DSB: тариф < 5% та > 2%",
		SummaryDanish:    "B&O og H&M melder om <10% vækst &amp; stabilitet.",
		SummaryUkrainian: "Компанії B&O та H&M: ріст <10%.",
		Category:         "business",
	}

	out := FormatNewsWithImage(n)
	if strings.Contains(out, "<5%") || strings.Contains(out, "<10%") || strings.Contains(out, "< 5%") {
		t.Fatalf("expected raw '<' to be escaped in HTML output, got: %q", out)
	}
	if !strings.Contains(out, "Mærsk &amp; DSB") || !strings.Contains(out, "B&amp;O") {
		t.Fatalf("expected raw '&' to be escaped as '&amp;' in HTML output, got: %q", out)
	}
	if strings.Contains(out, "&amp;amp;") {
		t.Fatalf("expected existing '&amp;' not to be double-escaped, got: %q", out)
	}
}

func TestBuildExpandableBlockquote_NoDuplicateFlagEmoji(t *testing.T) {
	n := News{
		Title:        "Test title",
		Category:     "economy",
		WhyItMatters: "Подібні шахрайства можуть торкнутися фінансів мешканців.",
		FunFact:      "🇩🇰 У Данії діє спеціальний підрозділ поліції з фінансових злочинів.",
	}

	out := FormatNewsWithImage(n)
	if strings.Contains(out, "🇩🇰 🇩🇰") || strings.Contains(out, "🇩🇰 <i>🇩🇰") {
		t.Fatalf("expected no duplicate Danish flag emoji in fun fact block, got: %q", out)
	}
	if !strings.Contains(out, "🇩🇰 <i>У Данії діє спеціальний підрозділ") {
		t.Fatalf("expected single Danish flag before italicized fun fact, got: %q", out)
	}
}

func TestBuildCopyTextSnippet(t *testing.T) {
	n := News{
		TitleDanish:   "Nye regler for Forskudsopgørelse og Boligstøtte",
		SummaryDanish: "Nye regler for Forskudsopgørelse og Boligstøtte. Borgere skal tjekke skat.dk inden 15. november. Derefter gælder nye satser.",
	}
	snippet := BuildCopyTextSnippet(n)
	if snippet == "" {
		t.Fatalf("expected non-empty copy text snippet")
	}
	if len([]rune(snippet)) > 256 {
		t.Fatalf("expected copy text snippet <= 256 runes, got %d", len([]rune(snippet)))
	}
	if !strings.Contains(snippet, "Forskudsopgørelse") {
		t.Fatalf("expected snippet to contain Danish keyword, got %q", snippet)
	}
}

func TestFormatLongreadTeaserAndBody_ShareBuilderWithoutHeaderDup(t *testing.T) {
	n := News{
		Title:            "Ny reform",
		TitleDanish:      "Ny reform for skoler",
		TitleUkrainian:   "Нова реформа для шкіл",
		TLDR:             "Важливе рішення",
		SummaryDanish:    "Dansk forklaring.",
		SummaryUkrainian: "Українське пояснення.",
		WhyItMatters:     "Краща освіта.",
		FunFact:          "У Данії багато шкіл.",
		Category:         "education",
		Tags:             []string{"школи"},
	}

	teaser := FormatLongreadTeaser(n)
	if !strings.Contains(teaser, "ОСВІТА") || !strings.Contains(teaser, "Важливе рішення") {
		t.Fatalf("expected header and TLDR in teaser, got %q", teaser)
	}

	body := FormatLongreadBody(n)
	if strings.Contains(body, "ОСВІТА") || strings.Contains(body, "Важливе рішення") {
		t.Fatalf("expected body not to duplicate teaser header/TLDR, got %q", body)
	}
	if !strings.Contains(body, "🇩🇰 <b>Ny reform for skoler</b>") || !strings.Contains(body, "🇺🇦 <b>Нова реформа для шкіл</b>") {
		t.Fatalf("expected bilingual blocks in longread body, got %q", body)
	}
	if !strings.Contains(body, "#школи") || !strings.Contains(body, "Краща освіта.") {
		t.Fatalf("expected tags and why_it_matters in longread body, got %q", body)
	}
}

