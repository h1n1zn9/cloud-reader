package archiver

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type VolumeGroup struct {
	Label    string
	Chapters []ChapterInput
}

var (
	chNumPrefixRe = regexp.MustCompile(`^\s*\d+\s*[|｜]\s*`)
	volNumberedRe = regexp.MustCompile(`(?i)^第\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*([卷巻冊册集部])([-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?(?:\s|$|[：:·\-—_【（(\[])`)
	volPrefixRe   = regexp.MustCompile(`^(?:卷|巻)\s*([0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9０-９]+)?)\s*(上|中|下)?(?:\s|$|[：:·\-—_【（(\[])`)
	volEnglishRe  = regexp.MustCompile(`(?i)^(?:vol\.?|volume)\s*([0-9０-９]+(?:\.[0-9０-９]+)?)\s*(上|中|下|after|before|extra|ex|sp)?(?:\s|$|[：:·\-—_【（(\[])`)
	volDecimalRe  = regexp.MustCompile(`^([0-9０-９]{1,2}\.[0-9０-９]+)\s+\S+`)
	volEpRe       = regexp.MustCompile(`(?i)^(Ep|Alter)\.?\s*([0-9０-９]+(?:\.[0-9０-９]+)?)(?:\s|$)`)
	volPreStoryRe = regexp.MustCompile(`^(前日[譚谭])(?:[^\n]*?(〈[上中下]〉|（[上中下]）|\([上中下]\)))?\s+\S+`)
	volShortSeqRe = regexp.MustCompile(`^(?:(?:DB|BD)特典\s+\S+\s+)?(結|新)\s*([0-9０-９]+)\s+\S+`)
	volNamedRe    = regexp.MustCompile(`(?i)^(SSS短篇集|SS短篇集|短篇集[0-9０-９零一二三四五六七八九十]*|生賀短篇|外[傳传][0-9０-９零一二三四五六七八九十]*|番外篇?[0-9０-９零一二三四五六七八九十]*|Web番外(?:\s+\S+)?|Special\s+book|特典集?[0-9０-９零一二三四五六七八九十]*|單行本|单行本|Web版|文[庫库]版|書[籍书]版)(?:\s+\S+|$)`)
)

func toHalfWidthDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '０' && r <= '９' {
			b.WriteRune('0' + (r - '０'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parseCNOrArabicNumber(raw string) (int, string, bool) {
	s := strings.TrimSpace(toHalfWidthDigits(raw))
	if s == "" {
		return 0, "", false
	}
	if strings.Contains(s, ".") {
		parts := strings.SplitN(s, ".", 2)
		intPart, _, ok := parseCNOrArabicNumber(parts[0])
		if !ok {
			return 0, "", false
		}
		frac := strings.TrimSpace(parts[1])
		if frac == "" {
			return intPart, "", true
		}
		return intPart, "." + frac, true
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 {
		return n, "", true
	}

	digits := map[rune]int{
		'零': 0, '〇': 0,
		'一': 1, '二': 2, '兩': 2, '两': 2, '三': 3, '四': 4,
		'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
	}
	units := map[rune]int{
		'十': 10, '百': 100, '千': 1000,
	}
	total := 0
	cur := 0
	hasAny := false
	for _, r := range s {
		if d, ok := digits[r]; ok {
			cur = d
			hasAny = true
		} else if u, ok := units[r]; ok {
			hasAny = true
			if cur == 0 {
				cur = 1
			}
			total += cur * u
			cur = 0
		} else {
			return 0, "", false
		}
	}
	if !hasAny {
		return 0, "", false
	}
	return total + cur, "", true
}

func formatZeroPaddedVol(num int, frac, unit, sub string) string {
	switch unit {
	case "巻":
		unit = "卷"
	case "册":
		unit = "冊"
	case "":
		unit = "卷"
	}
	sub = strings.TrimSpace(strings.ReplaceAll(sub, "－", "-"))
	sub = strings.ReplaceAll(sub, " ", "")
	sub = strings.ReplaceAll(sub, "后篇", "後篇")
	sub = strings.ReplaceAll(sub, "外传", "外傳")
	if sub != "" {
		// Keep ASCII suffix lowercase (e.g. "-after")
		lowerSub := strings.ToLower(sub)
		if strings.HasPrefix(lowerSub, "after") || strings.HasPrefix(lowerSub, "before") ||
			strings.HasPrefix(lowerSub, "extra") || lowerSub == "ex" || lowerSub == "sp" {
			sub = "-" + lowerSub
		} else if strings.HasPrefix(lowerSub, "-after") || strings.HasPrefix(lowerSub, "-before") ||
			strings.HasPrefix(lowerSub, "-extra") || lowerSub == "-ex" || lowerSub == "-sp" {
			sub = lowerSub
		}
	}
	if frac != "" {
		return fmt.Sprintf("第%02d%s%s%s", num, frac, unit, sub)
	}
	return fmt.Sprintf("第%02d%s%s", num, unit, sub)
}

// ExtractVolumeLabel parses a light-novel chapter title such as
// "0005 | 第一卷 第三章 校長的高速巴結手" or "第四卷-after 序章"
// and returns a normalized, zero-padded sortable volume label (e.g. "第01卷", "第04卷-after").
// Returns "" if the chapter title does not contain a recognizable volume marker.
func ExtractVolumeLabel(chapterName string) string {
	s := strings.TrimSpace(chNumPrefixRe.ReplaceAllString(strings.TrimSpace(chapterName), ""))
	if s == "" {
		return ""
	}
	if m := volNumberedRe.FindStringSubmatch(s); len(m) >= 3 {
		if num, frac, ok := parseCNOrArabicNumber(m[1]); ok && num >= 0 {
			sub := ""
			if len(m) >= 4 {
				sub = m[3]
			}
			return formatZeroPaddedVol(num, frac, m[2], sub)
		}
	}
	if m := volPrefixRe.FindStringSubmatch(s); len(m) >= 2 {
		if num, frac, ok := parseCNOrArabicNumber(m[1]); ok && num >= 0 {
			sub := ""
			if len(m) >= 3 {
				sub = m[2]
			}
			return formatZeroPaddedVol(num, frac, "卷", sub)
		}
	}
	if m := volEnglishRe.FindStringSubmatch(s); len(m) >= 2 {
		if num, frac, ok := parseCNOrArabicNumber(m[1]); ok && num >= 0 {
			sub := ""
			if len(m) >= 3 {
				sub = m[2]
			}
			return formatZeroPaddedVol(num, frac, "卷", sub)
		}
	}
	if m := volDecimalRe.FindStringSubmatch(s); len(m) >= 2 {
		if num, frac, ok := parseCNOrArabicNumber(m[1]); ok && num >= 0 && frac != "" {
			return formatZeroPaddedVol(num, frac, "卷", "")
		}
	}
	if m := volEpRe.FindStringSubmatch(s); len(m) >= 3 {
		if num, frac, ok := parseCNOrArabicNumber(m[2]); ok && num >= 0 {
			pfx := "Ep."
			if strings.EqualFold(m[1], "alter") {
				pfx = "Alter."
			}
			return fmt.Sprintf("%s%02d%s", pfx, num, frac)
		}
	}
	if m := volPreStoryRe.FindStringSubmatch(s); len(m) >= 2 {
		sub := ""
		if len(m) >= 3 {
			sub = strings.TrimSpace(m[2])
		}
		return "前日譚" + sub
	}
	if m := volShortSeqRe.FindStringSubmatch(s); len(m) >= 3 {
		if num, _, ok := parseCNOrArabicNumber(m[2]); ok && num >= 0 {
			return fmt.Sprintf("%s%02d", m[1], num)
		}
	}
	if m := volNamedRe.FindStringSubmatch(s); len(m) >= 2 {
		lbl := strings.TrimSpace(m[1])
		lbl = strings.ReplaceAll(lbl, "外传", "外傳")
		lbl = strings.ReplaceAll(lbl, "文库版", "文庫版")
		lbl = strings.ReplaceAll(lbl, "书籍版", "書籍版")
		lbl = strings.ReplaceAll(lbl, "单行本", "單行本")
		low := strings.ToLower(lbl)
		if low == "web版" {
			lbl = "Web版"
		} else if strings.HasPrefix(low, "special") {
			lbl = "Special book"
		} else if strings.HasPrefix(low, "web番外") {
			lbl = "Web番外" + lbl[len("web番外"):]
			lbl = strings.ReplaceAll(lbl, " ", "_")
		}
		return lbl
	}
	return ""
}

// GroupChaptersByVolume groups consecutive novel chapters by their volume label
// so each volume can be archived into its own standalone EPUB/MD file.
// Returns (groups, hasVolumes). If no volume markers are found, returns a single unlabeled group and false.
func GroupChaptersByVolume(chapters []ChapterInput) ([]VolumeGroup, bool) {
	if len(chapters) == 0 {
		return nil, false
	}
	labels := make([]string, len(chapters))
	hasAny := false
	for i, ch := range chapters {
		lbl := ExtractVolumeLabel(ch.Name)
		labels[i] = lbl
		if lbl != "" {
			hasAny = true
		}
	}
	if !hasAny {
		return []VolumeGroup{{Label: "", Chapters: chapters}}, false
	}

	// Fill unlabeled chapters by inheriting the nearest previous volume (or first upcoming volume for leading items)
	firstLabel := ""
	for _, lbl := range labels {
		if lbl != "" {
			firstLabel = lbl
			break
		}
	}
	cur := firstLabel
	for i := range labels {
		if labels[i] != "" {
			cur = labels[i]
		} else {
			labels[i] = cur
		}
	}

	var groups []VolumeGroup
	for i, ch := range chapters {
		lbl := labels[i]
		if len(groups) == 0 || groups[len(groups)-1].Label != lbl {
			groups = append(groups, VolumeGroup{Label: lbl, Chapters: []ChapterInput{ch}})
		} else {
			groups[len(groups)-1].Chapters = append(groups[len(groups)-1].Chapters, ch)
		}
	}
	return groups, true
}

// --- Leading Duplicate Title Deduplication ---

var (
	htmlTagStripRe   = regexp.MustCompile(`(?s)<[^>]+>`)
	leadingWrapperRe = regexp.MustCompile(`(?is)^(\s*(?:<(?:article|section|div|header)\b[^>]*>\s*)*)`)
	leadingHeadingRe = regexp.MustCompile(`(?is)^<(h[1-6]|p)\b[^>]*>(.*?)</(?:h[1-6]|p)>\s*`)
	volPrefixStripRe = regexp.MustCompile(`(?i)^(?:第\s*[0-9０-９零〇一二三四五六七八九十百兩两]+(?:\.[0-9]+)?\s*[卷巻冊册集部](?:[-－]?(?:上|中|下|前篇|後篇|后篇|完|after|before|extra|ex|sp|番外|外傳|外传))?|短篇集[0-9一二三四五六七八九十]*|外[傳传][0-9一二三四五六七八九十]*|番外篇?[0-9一二三四五六七八九十]*)\s+`)
)

func normalizeHeadingKey(s string) string {
	s = htmlTagStripRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.TrimSpace(chNumPrefixRe.ReplaceAllString(strings.TrimSpace(s), ""))
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || strings.ContainsRune("|｜:：-－—_·•「」『』【】()（）[].,，。、!！?？", r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isDuplicateHeadingText(candidate, chName string) bool {
	kCand := normalizeHeadingKey(candidate)
	kTitle := normalizeHeadingKey(chName)
	if kCand == "" || kTitle == "" {
		return false
	}
	if kCand == kTitle {
		return true
	}
	// Also check after stripping volume prefix from chName (e.g. "第一卷 第三章 XX" vs "第三章 XX")
	strippedTitle := strings.TrimSpace(chNumPrefixRe.ReplaceAllString(strings.TrimSpace(chName), ""))
	strippedTitle = strings.TrimSpace(volPrefixStripRe.ReplaceAllString(strippedTitle, ""))
	kStripped := normalizeHeadingKey(strippedTitle)
	if kStripped != "" && (kCand == kStripped || strings.HasSuffix(kCand, kStripped) || strings.HasSuffix(kStripped, kCand)) {
		if len([]rune(kCand)) >= 2 && len([]rune(kStripped)) >= 2 {
			return true
		}
	}
	return false
}

// StripLeadingDuplicateTitleHTML removes a leading <h1>..<h6> (or short <p>) from chapter HTML
// (including inside a wrapping <article>/<div>/<section>) when its text duplicates chName.
func StripLeadingDuplicateTitleHTML(bodyHTML, chName string) string {
	cur := bodyHTML
	for pass := 0; pass < 2; pass++ {
		wm := leadingWrapperRe.FindStringSubmatchIndex(cur)
		prefixEnd := 0
		if len(wm) >= 2 {
			prefixEnd = wm[1]
		}
		rest := cur[prefixEnd:]
		hm := leadingHeadingRe.FindStringSubmatchIndex(rest)
		if len(hm) < 6 {
			break
		}
		tag := strings.ToLower(rest[hm[2]:hm[3]])
		if !strings.HasPrefix(strings.ToLower(rest[hm[5]:]), "</"+tag) {
			break
		}
		inner := rest[hm[4]:hm[5]]
		plain := strings.TrimSpace(html.UnescapeString(htmlTagStripRe.ReplaceAllString(inner, "")))
		// For <p>, only strip if it's short and contains no images
		if tag == "p" {
			if len([]rune(plain)) > 100 || strings.Contains(strings.ToLower(inner), "<img") {
				break
			}
		}
		if !isDuplicateHeadingText(plain, chName) {
			break
		}
		cur = cur[:prefixEnd] + rest[hm[1]:]
	}
	return cur
}

// StripLeadingDuplicateTitleMD removes a leading Markdown heading or duplicate title line from mdBody.
func StripLeadingDuplicateTitleMD(mdBody, chName string) string {
	lines := strings.Split(strings.ReplaceAll(mdBody, "\r\n", "\n"), "\n")
	removed := 0
	i := 0
	for i < len(lines) && removed < 2 {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			i++
			continue
		}
		candidate := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if len([]rune(candidate)) <= 100 && isDuplicateHeadingText(candidate, chName) {
			i++
			removed++
			continue
		}
		break
	}
	if removed == 0 {
		return mdBody
	}
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	return strings.Join(lines[i:], "\n")
}

// UniqueVolumeLabel reserves a case-insensitive filename within one book.
func UniqueVolumeLabel(label string, used map[string]int) string {
	base := SafeFileName(label)
	key := strings.ToLower(base)
	if used[key] == 0 {
		used[key] = 1
		return label
	}
	for {
		used[key]++
		suffix := fmt.Sprintf("_p%d", used[key])
		r := []rune(base)
		candidate := string(r[:min(len(r), 70-len(suffix))]) + suffix
		k := strings.ToLower(candidate)
		if used[k] == 0 {
			used[k] = 1
			return candidate
		}
	}
}
