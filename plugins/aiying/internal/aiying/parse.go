package aiying

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"dev.09a.aiying/internal/resources"
)

type Entity struct {
	Label, URL string
	Offset     int
}
type Button struct{ Text, Data string }
type Message struct {
	ID       int32
	Text     string
	Entities []Entity
	Buttons  []Button
}

type Candidate struct {
	Title    string
	URL      string
	Password string
	Kind     string
	Quality  string
	Size     string
	Scope    string
	Season   int
	Episodes []int
	Through  int
	RawText  string
}

var (
	shareLink           = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-]+(?:\?[^\s<>"'\x60，。；【】]*)?`)
	ed2kLink            = regexp.MustCompile(`(?i)ed2k://\|file\|[^|\r\n]+\|[0-9]+\|[a-f0-9]{32}(?:\|h=[a-z2-7]{32})?\|/[^\s<>\x60，。；【】]*`)
	magnetLink          = regexp.MustCompile(`(?i)magnet:\?[^\s<>"'\x60，。；【】]+`)
	resourceLinks       = regexp.MustCompile(shareLink.String() + "|" + ed2kLink.String() + "|" + magnetLink.String())
	passcode            = regexp.MustCompile(`(?i)(?:提取码|访问码|密码|password)\s*[:：=]?\s*([a-z0-9_-]+)`)
	passcodeStrip       = regexp.MustCompile(`(?i)[\s(（\[【,，;；|/-]*(?:提取码|访问码|密码|password)\s*[:：=]?\s*[a-z0-9_-]+[)）\]】]*`)
	tmdbLabel           = regexp.MustCompile(`(?i)(?:tmdb(?:[ _-]*id)?[\s_:#=-]*|themoviedb\.org/(?:tv|movie)/)([0-9]+)`)
	seasonLabel         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,2})(?:\b|E|[^a-z0-9])|第\s*([0-9]{1,2}|[一二两三四五六七八九十]+)\s*季`)
	episodeTail         = regexp.MustCompile(`(?i)^E(?:P)?[0-9]|^[0-9]`)
	episodeLabel        = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:S[0-9]{1,2}[ ._-]*)?E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?|第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
	packTotalLabel      = regexp.MustCompile(`全\s*([0-9]+)\s*集`)
	packLabel           = regexp.MustCompile(`(?i)全\s*[0-9]+\s*集|complete\s+season|complete|全集|全季|整季|完结`)
	ongoingLabel        = regexp.MustCompile(`更(?:新)?至\s*(?:第\s*)?([0-9]+)\s*集|热更`)
	tvSeriesFeature     = regexp.MustCompile(`(?i)全\s*[0-9]+\s*集|更(?:新)?至\s*(?:第\s*)?[0-9]+\s*集|complete\s+season|全集|全季|整季|热更`)
	qualityLabel        = regexp.MustCompile(`(?i)2160p|1080p|720p|8K|4K|remux`)
	sizeLabel           = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*(?:[TGM](?:i?B)?)\b`)
	unsafeSearch        = regexp.MustCompile(`(?i)://|(?:115\.com|115cdn\.com|anxia\.com)\s*/|^[/!@]`)
	movieLabel          = regexp.MustCompile(`(?i)[\[【]\s*(?:[^\s\]】]{0,12}电影|movie|film)\s*[\]】]`)
	tvLabel             = regexp.MustCompile(`(?i)[\[【]\s*(?:电视剧|剧集|连续剧|短剧|国产剧|美剧|韩剧|日剧|动漫|综艺|tv)\s*[\]】]`)
	gapMetadataCN       = regexp.MustCompile(`杜比全景声|杜比视界|杜比音效|蓝光原盘|国粤双语|中英双语|国英双语|中英字幕|简繁中字|简繁字幕|特效字幕|中文字幕|高码率|高码|臻彩|蓝光|原盘|超清|高清|双语|多语|国语|粤语|英语|日语|韩语|简繁|简体|繁体|特效|中字|双字|内封|内嵌|外挂|无字|官译`)
	gapMetadataASCII    = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*(?:TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M|K)|[0-9]{3,4}x[0-9]{3,4}|(?:(?:UHD[\s._-]*)?BD[\s._-]*)?(?:4320p|2160p|1440p|1080p|1080i|720p|576p|480p|[248]K)|[0-9]{2,3}(?:\.[0-9]+)?\s*fps|(?:12|10|8)[ -]?bit|Dolby[\s._-]*Vision|Dolby[\s._-]*Atmos|DTS[-._\s]*HD[-._\s]*Master(?:\s*Audio)?|DTS[-._\s]*HD[-._\s]*MA|DTS[-._\s]*HD[-._\s]*HRA|DTS[-._\s]*HD|DTS[-:._\s]*X|DTS|DVDRip|DVDScr|DVD[59]|DVD|DoVi|DV|HDR10Plus|HDR10\+|HDR10|HDR|WEB-?DL|WEBRip|WEB|Blu-?Ray|BDRip|BDMV|BD|DD\+[ ._-]*[0-9]\.[0-9]|DD\+|DDP[ ._-]*[0-9]\.[0-9]|DDP|DD[ ._-]*[0-9]\.[0-9]|DD|AAC[ ._-]*[0-9]\.[0-9]|AAC|E-?AC-?3|AC-?3|H\.?26[45]|x26[45]|MPEG-?[24]|VC-?1|TrueHD|REMUX|Atmos|HEVC|HDTV|IMAX|ALAC|FLAC|LPCM|Opus|EDR|HLG|SDR|UHD|ISO|AVC|AV1|VP9|PCM|MP3|HQ|[257]\.[01]\.[24]|[257]\.[01]`)
	ed2kSubItemCN       = regexp.MustCompile(`第\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[-~–—]\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[季集话期]|第\s*(?:[0-9]{1,3}|[零一二两三四五六七八九十百]+)\s*[季集话期]|更(?:新)?至\s*(?:第\s*)?[0-9]+\s*[集话期]|全\s*[0-9]+\s*[集话期]|全集|全季|整季|完结`)
	ed2kSubItemASCII    = regexp.MustCompile(`(?i)S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}v[0-9]+|S[0-9]{1,2}[ ._-]*EP[0-9]{1,3}|S[0-9]{1,2}[ ._-]*E[0-9]{1,3}|[0-9]{1,2}x[0-9]{1,3}v[0-9]+|[0-9]{1,2}x[0-9]{1,3}|Season\s*[0-9]{1,2}|S[0-9]{1,2}|Episode\s*[._-]?\s*[0-9]{1,3}(?:v[0-9]+)?|EP[0-9]{1,3}v[0-9]+|E[0-9]{1,3}v[0-9]+|EP[0-9]{1,3}|E[0-9]{1,3}|(?:Volume|Vol|Part|Disc|Disk|CD)\s*[._-]?\s*[0-9]{1,3}(?:v[0-9]+)?`)
	ed2kIndexTokenASCII = regexp.MustCompile(`(?i)[0-9]{1,3}v[0-9]+|[0-9]{1,3}`)
)

func init() {
	gapMetadataCN.Longest()
	gapMetadataASCII.Longest()
	ed2kSubItemCN.Longest()
	ed2kSubItemASCII.Longest()
	ed2kIndexTokenASCII.Longest()
}

// CleanDisplayTitle strips any embedded passcode snippets from a display title
// so share passwords are never exposed in search card headings or classification.
func CleanDisplayTitle(title string) string {
	cleaned := passcodeStrip.ReplaceAllString(title, " ")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return strings.Trim(cleaned, " -|/:：,，;；")
}

func extractPasscode(text string) string {
	for _, m := range passcode.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 && publicSharePasscode.MatchString(m[1]) {
			return m[1]
		}
	}
	return ""
}

func isPasscodeOnlyLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || hasResourceLink(trimmed) || !passcode.MatchString(trimmed) {
		return false
	}
	rest := passcodeStrip.ReplaceAllString(trimmed, "")
	return strings.TrimFunc(rest, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) == ""
}

func matchingCloseBracket(open rune) (rune, bool) {
	switch open {
	case '(':
		return ')', true
	case '（':
		return '）', true
	case '[':
		return ']', true
	case '【':
		return '】', true
	default:
		return 0, false
	}
}

func matchingOpenBracket(close rune) (rune, bool) {
	switch close {
	case ')':
		return '(', true
	case '）':
		return '（', true
	case ']':
		return '[', true
	case '】':
		return '【', true
	default:
		return 0, false
	}
}

func hasUnclosedOpenBracket(s string, open, close rune) bool {
	depth := 0
	for _, r := range s {
		if r == open {
			depth++
		} else if r == close && depth > 0 {
			depth--
		}
	}
	return depth > 0
}

// consumeFirstPasscode extracts at most one valid passcode from gap and removes
// that passcode segment from gap, returning (code, textBefore, textAfter, true).
func consumeFirstPasscode(gap string) (code string, before string, after string, ok bool) {
	matches := passcode.FindAllStringSubmatchIndex(gap, -1)
	for _, loc := range matches {
		if len(loc) < 4 || loc[2] < 0 || loc[3] < loc[2] {
			continue
		}
		candidate := gap[loc[2]:loc[3]]
		if !publicSharePasscode.MatchString(candidate) {
			continue
		}
		start, end := loc[0], loc[1]
		leftTrim := strings.TrimRightFunc(gap[:start], unicode.IsSpace)
		rightTrim := strings.TrimLeftFunc(gap[end:], unicode.IsSpace)
		var consumedMatchingCloseFor rune
		if len(leftTrim) > 0 && len(rightTrim) > 0 {
			openRune, openSize := utf8.DecodeLastRuneInString(leftTrim)
			closeRune, closeSize := utf8.DecodeRuneInString(rightTrim)
			if wantClose, isOpen := matchingCloseBracket(openRune); isOpen && closeRune == wantClose {
				start = len(leftTrim) - openSize
				end = len(gap) - len(rightTrim) + closeSize
			} else if wantOpen, isClose := matchingOpenBracket(closeRune); isClose && hasUnclosedOpenBracket(gap[:start], wantOpen, closeRune) {
				end = len(gap) - len(rightTrim) + closeSize
				consumedMatchingCloseFor = wantOpen
			}
		}
		leftPart := strings.TrimSpace(strings.TrimRight(gap[:start], " ,，;；|-/:："))
		if consumedMatchingCloseFor != 0 && strings.HasPrefix(leftPart, string(consumedMatchingCloseFor)) {
			leftPart = strings.TrimSpace(strings.TrimLeft(leftPart[utf8.RuneLen(consumedMatchingCloseFor):], " ,，;；|-/:："))
		}
		rightPart := strings.TrimSpace(strings.TrimLeft(gap[end:], " ,，;；|-/:："))
		return candidate, leftPart, rightPart, true
	}
	return "", gap, "", false
}

// mergeED2KBlockHeading merges a tightly adjacent standalone heading with the
// first ED2K link's inline prefix label, stripping passcodes from both and
// deduplicating repeated tokens while preserving original token order.
func mergeED2KBlockHeading(standaloneHeading, inlinePrefix string) string {
	h1 := CleanDisplayTitle(standaloneHeading)
	h2 := CleanDisplayTitle(inlinePrefix)
	if h1 == "" {
		return h2
	}
	if h2 == "" || strings.EqualFold(h1, h2) {
		return h1
	}
	seen := make(map[string]bool)
	for _, tok := range strings.Fields(h1) {
		seen[strings.ToLower(tok)] = true
	}
	var extra []string
	for _, tok := range strings.Fields(h2) {
		key := strings.ToLower(tok)
		if seen[key] {
			continue
		}
		seen[key] = true
		extra = append(extra, tok)
	}
	if len(extra) == 0 {
		return h1
	}
	return h1 + " " + strings.Join(extra, " ")
}

func hasAlphaNumRune(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r)
	}) >= 0
}

func isASCIIAlphaNumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func stripASCIIBounded(s string, re *regexp.Regexp) string {
	var b strings.Builder
	copied := 0
	pos := 0
	for pos < len(s) {
		loc := re.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := pos + loc[1]
		if end <= start {
			pos = start + 1
			continue
		}
		leftOK := start == 0 || !isASCIIAlphaNumByte(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNumByte(s[end])
		if leftOK && !rightOK {
			for end2 := end - 1; end2 > start; end2-- {
				if !isASCIIAlphaNumByte(s[end2]) {
					if sub := re.FindStringIndex(s[start:end2]); sub != nil && sub[0] == 0 && sub[1] == end2-start {
						end = end2
						rightOK = true
						break
					}
				}
			}
		}
		if leftOK && rightOK {
			b.WriteString(s[copied:start])
			b.WriteByte(' ')
			copied = end
			pos = end
		} else {
			pos = start + 1
		}
	}
	if copied == 0 {
		return s
	}
	b.WriteString(s[copied:])
	return b.String()
}

// isGapMetadataOnly reports whether text preceding a passcode in the gap between
// link[i] and link[i+1] contains only whitespace, punctuation, file sizes, or
// pure quality/spec annotations (meaning the passcode segment belongs to link[i])
// rather than a substantive new title heading for link[i+1].
func isGapMetadataOnly(before string) bool {
	trimmed := strings.TrimSpace(before)
	if trimmed == "" {
		return true
	}
	if movieLabel.MatchString(trimmed) || tvLabel.MatchString(trimmed) || tmdbLabel.MatchString(trimmed) {
		return false
	}
	stripped := gapMetadataCN.ReplaceAllString(trimmed, " ")
	stripped = stripASCIIBounded(stripped, gapMetadataASCII)
	return !hasAlphaNumRune(stripped)
}

// isNewED2KBlockHeading reports whether an inline prefix on an ED2K line inside
// an active ED2K block introduces a new resource block heading (explicit title,
// media-type tag like [电影]/[剧集], or TMDB tag) rather than a sub-item/episode/spec continuation.
func isNewED2KBlockHeading(inlineLabel string) bool {
	trimmed := strings.TrimSpace(inlineLabel)
	if trimmed == "" {
		return false
	}
	if movieLabel.MatchString(trimmed) || tvLabel.MatchString(trimmed) || tmdbLabel.MatchString(trimmed) {
		return true
	}
	stripped := ed2kSubItemCN.ReplaceAllString(trimmed, " ")
	stripped = stripASCIIBounded(stripped, ed2kSubItemASCII)
	stripped = gapMetadataCN.ReplaceAllString(stripped, " ")
	stripped = stripASCIIBounded(stripped, gapMetadataASCII)
	stripped = stripASCIIBounded(stripped, ed2kIndexTokenASCII)
	return hasAlphaNumRune(stripped)
}

func is115Link(link string) bool {
	lower := strings.ToLower(strings.TrimSpace(link))
	return !strings.HasPrefix(lower, "ed2k://") && !strings.HasPrefix(lower, "magnet:") && shareLink.MatchString(link)
}

func isFullTVQuery(q resources.Query) bool {
	return q.MediaType == "tv" && !q.SeasonSpecified && q.Season == 0 && len(q.Episodes) == 0
}

type parsedED2K struct {
	candidate Candidate
	sizeBytes uint64
	hash      string
}

func parseED2KLink(link string) (name string, size uint64, normalizedURL string, md4Hex string, ok bool) {
	if ed2kLink.FindString(link) != link || !strings.HasSuffix(link, "|/") {
		return "", 0, "", "", false
	}
	fields := strings.Split(link, "|")
	if len(fields) < 6 {
		return "", 0, "", "", false
	}
	parsedSize, err := strconv.ParseUint(fields[3], 10, 64)
	parsedName, nameErr := url.PathUnescape(fields[2])
	if err != nil || nameErr != nil || parsedSize == 0 || parsedSize > 1<<63-1 || len(parsedName) > 1024 || !utf8.ValidString(parsedName) ||
		strings.Trim(parsedName, " ") != parsedName || parsedName == "" || parsedName == "." || parsedName == ".." ||
		strings.ContainsAny(parsedName, "/\\|%:\"<>\x60") || strings.IndexFunc(parsedName, func(r rune) bool {
		return unicode.Is(unicode.C, r) || (r != ' ' && unicode.IsSpace(r))
	}) >= 0 {
		return "", 0, "", "", false
	}
	normalizedName := strings.ReplaceAll(url.QueryEscape(parsedName), "+", "%20")
	aich := ""
	if len(fields) == 7 {
		aich = "|h=" + strings.ToUpper(strings.TrimPrefix(strings.ToLower(fields[5]), "h="))
	}
	md4 := strings.ToLower(fields[4])
	return parsedName, parsedSize, fmt.Sprintf("ed2k://|file|%s|%d|%s%s|/", normalizedName, parsedSize, strings.ToUpper(fields[4]), aich), md4, true
}

func formatBytesSize(size uint64) string {
	switch {
	case size >= 1<<40:
		return fmt.Sprintf("%.2f TB", float64(size)/(1<<40))
	case size >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	default:
		return fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
	}
}

func buildContextText(parts ...string) string {
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

type anchoredEntitySpan struct {
	absStart  int
	absEnd    int
	url       string
	label     string
	startLine int
	endLine   int
}

type lineLink struct {
	lineStart    int
	lineEnd      int
	absOffset    int
	isEntity     bool
	entityID     int
	isMultiStart bool
	isMultiEnd   bool
	url          string
	label        string
}

func Parse(m Message, q resources.Query, allowPack bool, magnet ...bool) []Candidate {
	type located struct {
		candidate Candidate
		offset    int
	}
	fullTV := isFullTVQuery(q)
	enableMagnet := len(magnet) > 0 && magnet[0]

	lines := strings.Split(m.Text, "\n")
	lineStarts := make([]int, len(lines))
	lineEnds := make([]int, len(lines))
	pos := 0
	for i, line := range lines {
		lineStarts[i] = pos
		lineEnds[i] = pos + len(line)
		pos += len(line) + 1
	}
	lineIndexAt := func(off int) int {
		if off < 0 || off > len(m.Text) {
			return -1
		}
		for i := range lines {
			if off >= lineStarts[i] && off <= lineEnds[i] {
				return i
			}
		}
		return -1
	}
	consumedPasscodeLines := make([]bool, len(lines))

	var found []located
	buildCandidate := func(blockPrefix, label, link, extra, explicitPass string) (Candidate, uint64, string, bool) {
		blockPrefix = strings.TrimSpace(blockPrefix)
		label = strings.TrimSpace(label)
		extra = strings.TrimSpace(extra)
		c := Candidate{}
		var ed2kBytes uint64
		var ed2kHash string
		var magnetDN string
		lowerLink := strings.ToLower(link)

		if strings.HasPrefix(lowerLink, "ed2k://") {
			name, size, normURL, hash, ok := parseED2KLink(link)
			if !ok {
				return Candidate{}, 0, "", false
			}
			c.Title, c.Kind, c.URL = name, "ed2k", normURL
			c.Size = fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
			ed2kBytes, ed2kHash = size, hash
		} else if strings.HasPrefix(lowerLink, "magnet:") {
			if !enableMagnet || magnetHash(link) == "" {
				return Candidate{}, 0, "", false
			}
			c.Kind, c.URL = "magnet", link
			magnetDN = extractMagnetDN(link)
			c.Title = CleanDisplayTitle(label)
			if c.Title == "" {
				c.Title = CleanDisplayTitle(magnetDN)
			}
			if c.Title == "" && extra != "" {
				c.Title = CleanDisplayTitle(extra)
			}
		} else {
			if !strings.Contains(link, "://") {
				link = "https://" + link
			}
			_, code, password := ParsePublicShareURL(link)
			if code == "" {
				return Candidate{}, 0, "", false
			}
			u, _ := url.Parse(link)
			c.Kind, c.URL, c.Password = "115", "https://"+strings.TrimPrefix(strings.ToLower(u.Host), "www.")+"/s/"+code, password
			if c.Password == "" && explicitPass != "" && publicSharePasscode.MatchString(explicitPass) {
				c.Password = explicitPass
			}
			c.Title = CleanDisplayTitle(label)
			if c.Title == "" && extra != "" {
				c.Title = CleanDisplayTitle(extra)
			}
		}

		// Strip passcodes BEFORE media-type, TMDB, quality/size classification and RawText capture.
		cleanPrefix := CleanDisplayTitle(blockPrefix)
		cleanLabel := CleanDisplayTitle(label)
		cleanExtra := CleanDisplayTitle(extra)
		cleanDN := CleanDisplayTitle(magnetDN)
		titleForContext := c.Title
		if c.Kind != "ed2k" {
			titleForContext = CleanDisplayTitle(c.Title)
		}

		contextText := buildContextText(cleanPrefix, cleanLabel, titleForContext, cleanDN, cleanExtra)
		c.RawText = contextText
		if !matchesTitle(contextText, q) {
			return Candidate{}, 0, "", false
		}
		if !matchScope(&c, contextText, q, allowPack) || (!fullTV && c.Kind != "115" && q.MediaType == "tv" && len(c.Episodes) == 0) {
			return Candidate{}, 0, "", false
		}
		c.Quality = qualityLabel.FindString(contextText)
		if c.Size == "" {
			c.Size = sizeLabel.FindString(contextText)
		}
		return c, ed2kBytes, ed2kHash, true
	}

	add := func(blockPrefix, label, link, extra, explicitPass string, offset int) {
		if c, _, _, ok := buildCandidate(blockPrefix, label, link, extra, explicitPass); ok {
			found = append(found, located{c, offset})
		}
	}

	// 1. Separate anchored TextURL entities from out-of-band unanchored entities.
	var rawAnchored []anchoredEntitySpan
	var unanchoredEntities []Entity
	for _, e := range m.Entities {
		if e.Label == "" || e.Label == e.URL {
			continue
		}
		start := e.Offset
		end := start + len(e.Label)
		if start >= 0 && end >= start && end <= len(m.Text) && m.Text[start:end] == e.Label {
			sl := lineIndexAt(start)
			el := lineIndexAt(end)
			if sl >= 0 && el >= sl {
				rawAnchored = append(rawAnchored, anchoredEntitySpan{
					absStart: start, absEnd: end, url: e.URL, label: e.Label, startLine: sl, endLine: el,
				})
				continue
			}
		}
		unanchoredEntities = append(unanchoredEntities, e)
	}

	slices.SortStableFunc(rawAnchored, func(a, b anchoredEntitySpan) int {
		if a.absStart != b.absStart {
			return a.absStart - b.absStart
		}
		return (b.absEnd - b.absStart) - (a.absEnd - a.absStart)
	})
	var anchored []anchoredEntitySpan
	for _, ae := range rawAnchored {
		if len(anchored) > 0 && ae.absStart < anchored[len(anchored)-1].absEnd {
			continue
		}
		anchored = append(anchored, ae)
	}

	for _, e := range unanchoredEntities {
		pass := ""
		if is115Link(e.URL) {
			pass = extractPasscode(e.Label)
		}
		add("", CleanDisplayTitle(e.Label), e.URL, "", pass, e.Offset)
	}

	// 2. Build unified, strictly sorted, non-overlapping lineLinks[i] combining TextURL entities and plain URLs.
	lineLinks := make([][]lineLink, len(lines))
	coveredByMultiEntity := make([]bool, len(lines))
	for id, ae := range anchored {
		if ae.startLine == ae.endLine {
			sl := ae.startLine
			lineLinks[sl] = append(lineLinks[sl], lineLink{
				lineStart: ae.absStart - lineStarts[sl],
				lineEnd:   ae.absEnd - lineStarts[sl],
				absOffset: ae.absStart,
				isEntity:  true,
				entityID:  id,
				url:       ae.url,
				label:     ae.label,
			})
		} else {
			sl, el := ae.startLine, ae.endLine
			lineLinks[sl] = append(lineLinks[sl], lineLink{
				lineStart:    ae.absStart - lineStarts[sl],
				lineEnd:      len(lines[sl]),
				absOffset:    ae.absStart,
				isEntity:     true,
				entityID:     id,
				isMultiStart: true,
				url:          ae.url,
				label:        ae.label,
			})
			for ml := sl + 1; ml < el; ml++ {
				coveredByMultiEntity[ml] = true
			}
			lineLinks[el] = append(lineLinks[el], lineLink{
				lineStart:  0,
				lineEnd:    ae.absEnd - lineStarts[el],
				absOffset:  ae.absStart,
				isEntity:   true,
				entityID:   id,
				isMultiEnd: true,
				url:        ae.url,
				label:      ae.label,
			})
		}
	}

	overlapsAnchored := func(absStart, absEnd int) bool {
		for _, ae := range anchored {
			if ae.absEnd <= absStart {
				continue
			}
			if ae.absStart >= absEnd {
				break
			}
			return true
		}
		return false
	}

	for i, line := range lines {
		if coveredByMultiEntity[i] {
			continue
		}
		for _, span := range resourceLinks.FindAllStringIndex(line, -1) {
			if span[0] > 0 && strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-@/", rune(line[span[0]-1])) {
				continue
			}
			absStart := lineStarts[i] + span[0]
			absEnd := lineStarts[i] + span[1]
			if overlapsAnchored(absStart, absEnd) {
				continue
			}
			lineLinks[i] = append(lineLinks[i], lineLink{
				lineStart: span[0],
				lineEnd:   span[1],
				absOffset: absStart,
				isEntity:  false,
				url:       line[span[0]:span[1]],
			})
		}
		if len(lineLinks[i]) > 1 {
			slices.SortStableFunc(lineLinks[i], func(a, b lineLink) int {
				if a.lineStart != b.lineStart {
					return a.lineStart - b.lineStart
				}
				if a.isEntity != b.isEntity {
					if a.isEntity {
						return -1
					}
					return 1
				}
				return (b.lineEnd - b.lineStart) - (a.lineEnd - a.lineStart)
			})
			dedup := lineLinks[i][:0]
			for _, lk := range lineLinks[i] {
				if len(dedup) > 0 && lk.lineStart < dedup[len(dedup)-1].lineEnd {
					continue
				}
				dedup = append(dedup, lk)
			}
			lineLinks[i] = dedup
		}
	}

	var ed2kGroup []parsedED2K
	var ed2kHeading string
	var ed2kOffset int
	ed2kBlockActive := false
	ed2kBlockHeading := ""
	currentHeading := ""
	pendingHeadingPasscode := ""
	multiEntityPrefix := make(map[int]string)

	flushED2KGroup := func() {
		if len(ed2kGroup) == 0 {
			return
		}
		defer func() {
			ed2kGroup = nil
			ed2kHeading = ""
			ed2kOffset = 0
		}()
		if len(ed2kGroup) == 1 {
			found = append(found, located{ed2kGroup[0].candidate, ed2kOffset})
			return
		}
		urls := make([]string, 0, len(ed2kGroup))
		rawNames := make([]string, 0, len(ed2kGroup))
		seenHash := map[string]bool{}
		var totalBytes uint64
		var allEpisodes []int
		commonSeason := 0
		seasonMixed := false
		quality := ""
		for _, item := range ed2kGroup {
			if item.hash != "" && seenHash[item.hash] {
				continue
			}
			if item.hash != "" {
				seenHash[item.hash] = true
			}
			urls = append(urls, item.candidate.URL)
			rawNames = append(rawNames, item.candidate.Title)
			totalBytes += item.sizeBytes
			allEpisodes = append(allEpisodes, item.candidate.Episodes...)
			if item.candidate.Season > 0 {
				if commonSeason == 0 {
					commonSeason = item.candidate.Season
				} else if commonSeason != item.candidate.Season {
					seasonMixed = true
				}
			}
			if quality == "" && item.candidate.Quality != "" {
				quality = item.candidate.Quality
			}
		}
		if len(urls) == 1 {
			found = append(found, located{ed2kGroup[0].candidate, ed2kOffset})
			return
		}
		slices.Sort(allEpisodes)
		allEpisodes = slices.Compact(allEpisodes)
		if seasonMixed {
			commonSeason = 0
		}
		title := CleanDisplayTitle(ed2kHeading)
		if title == "" || hasResourceLink(title) {
			title = fmt.Sprintf("%s 等 %d 个文件", ed2kGroup[0].candidate.Title, len(urls))
		} else {
			title = fmt.Sprintf("%s (%d 个文件)", title, len(urls))
		}
		merged := Candidate{
			Title:    title,
			URL:      strings.Join(urls, "\n"),
			Kind:     "ed2k",
			Quality:  quality,
			Size:     formatBytesSize(totalBytes),
			Season:   commonSeason,
			Episodes: allEpisodes,
			RawText:  strings.TrimSpace(CleanDisplayTitle(ed2kHeading) + "\n" + strings.Join(rawNames, "\n")),
		}
		if commonSeason > 0 {
			merged.Scope = fmt.Sprintf("S%02d", commonSeason)
			if len(allEpisodes) == 0 {
				merged.Scope += " 全季"
			} else {
				for _, ep := range allEpisodes {
					merged.Scope += fmt.Sprintf(" E%02d", ep)
				}
			}
		}
		found = append(found, located{merged, ed2kOffset})
	}

	resetED2KBlock := func() {
		flushED2KGroup()
		ed2kBlockActive = false
		ed2kBlockHeading = ""
	}

	// 3. Process lines sequentially with exclusive neighbor-to-neighbor gap segmentation.
	for i, line := range lines {
		links := lineLinks[i]
		if len(links) == 0 {
			resetED2KBlock()
			if coveredByMultiEntity[i] {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || consumedPasscodeLines[i] || isPasscodeOnlyLine(trimmed) {
				currentHeading = ""
				pendingHeadingPasscode = ""
			} else {
				pendingHeadingPasscode = extractPasscode(trimmed)
				currentHeading = CleanDisplayTitle(trimmed)
			}
			continue
		}

		lineHasOnlyED2K := true
		for _, lk := range links {
			if lk.isEntity || !strings.HasPrefix(strings.ToLower(lk.url), "ed2k://") {
				lineHasOnlyED2K = false
				break
			}
		}
		if !lineHasOnlyED2K {
			resetED2KBlock()
		}

		n := len(links)
		localPrefixes := make([]string, n)
		linkExtras := make([]string, n)
		linkPasses := make([]string, n)

		linkOwnURLOrLabelPass := func(lk lineLink) string {
			if !is115Link(lk.url) {
				return ""
			}
			raw := lk.url
			if !strings.Contains(raw, "://") {
				raw = "https://" + raw
			}
			if _, _, urlPass := ParsePublicShareURL(raw); urlPass != "" {
				return urlPass
			}
			if lk.isEntity {
				return extractPasscode(lk.label)
			}
			return ""
		}

		pre0 := line[:links[0].lineStart]
		if !links[0].isMultiStart && is115Link(links[0].url) {
			linkPasses[0] = linkOwnURLOrLabelPass(links[0])
			if linkPasses[0] == "" {
				linkPasses[0] = extractPasscode(pre0)
			}
		}
		localPrefixes[0] = CleanDisplayTitle(pre0)

		for k := 0; k < n; k++ {
			gapEnd := len(line)
			if k+1 < n {
				gapEnd = links[k+1].lineStart
			}
			gap := line[links[k].lineEnd:gapEnd]

			if k+1 < n {
				// Decouple gap ownership from overwriting left link[k]'s existing passcode:
				// whenever beforeCode is empty or pure size/quality/spec metadata for 115 link[k],
				// consume beforeCode + that passcode segment for link[k] (preserving any existing
				// passcode on link[k]) and pass only the remainder after that passcode to link[k+1].
				afterForRight := gap
				if !links[k].isMultiStart && is115Link(links[k].url) {
					if code, before, after, ok := consumeFirstPasscode(gap); ok && isGapMetadataOnly(before) {
						if linkPasses[k] == "" {
							linkPasses[k] = code
						}
						linkExtras[k] = CleanDisplayTitle(before)
						afterForRight = after
					}
				}

				if !links[k+1].isMultiStart && is115Link(links[k+1].url) {
					linkPasses[k+1] = linkOwnURLOrLabelPass(links[k+1])
					if linkPasses[k+1] == "" {
						linkPasses[k+1] = extractPasscode(afterForRight)
					}
				}
				localPrefixes[k+1] = CleanDisplayTitle(afterForRight)
			} else if !links[k].isMultiStart {
				if is115Link(links[k].url) && linkPasses[k] == "" {
					if code, before, after, ok := consumeFirstPasscode(gap); ok {
						linkPasses[k] = code
						linkExtras[k] = CleanDisplayTitle(before + " " + after)
					} else {
						linkExtras[k] = CleanDisplayTitle(gap)
					}
				} else {
					linkExtras[k] = CleanDisplayTitle(gap)
				}
			}
		}

		// Next-line passcode-only consumption applies exclusively to the final link on line i.
		lastIdx := n - 1
		if !links[lastIdx].isMultiStart && is115Link(links[lastIdx].url) &&
			i+1 < len(lines) && !consumedPasscodeLines[i+1] && isPasscodeOnlyLine(lines[i+1]) {
			if linkPasses[lastIdx] == "" {
				linkPasses[lastIdx] = extractPasscode(lines[i+1])
			}
			consumedPasscodeLines[i+1] = true
		}

		if lineHasOnlyED2K {
			for k, lk := range links {
				inlineLabel := localPrefixes[k]
				extra := linkExtras[k]
				if !ed2kBlockActive {
					// Merge tightly adjacent standalone currentHeading with the first ED2K link's
					// inline prefix label BEFORE filtering so all subsequent bare ED2K lines inherit both.
					ed2kBlockActive = true
					ed2kBlockHeading = mergeED2KBlockHeading(currentHeading, inlineLabel)
					currentHeading = ""
					pendingHeadingPasscode = ""
				} else if isNewED2KBlockHeading(inlineLabel) {
					// Already in an ED2K block, but this link carries an explicit new inline heading,
					// media-type tag, or TMDB identifier: close the previous group and switch the
					// active block heading BEFORE filtering so subsequent bare lines inherit the new block.
					flushED2KGroup()
					ed2kBlockHeading = CleanDisplayTitle(inlineLabel)
					currentHeading = ""
					pendingHeadingPasscode = ""
				}
				effLabel := inlineLabel
				if effLabel == "" {
					effLabel = ed2kBlockHeading
				}
				if c, sz, hash, ok := buildCandidate(ed2kBlockHeading, effLabel, lk.url, extra, ""); ok {
					if len(ed2kGroup) == 0 {
						ed2kHeading = ed2kBlockHeading
						ed2kOffset = lk.absOffset
					}
					ed2kGroup = append(ed2kGroup, parsedED2K{candidate: c, sizeBytes: sz, hash: hash})
				}
			}
			continue
		}

		lineHadInlineLabel := false
		sameLineHeading := ""
		for k, lk := range links {
			inlineLabel := localPrefixes[k]
			extra := linkExtras[k]
			pass := linkPasses[k]

			if lk.isMultiStart {
				if inlineLabel != "" {
					lineHadInlineLabel = true
					multiEntityPrefix[lk.entityID] = inlineLabel
				} else if currentHeading != "" {
					multiEntityPrefix[lk.entityID] = currentHeading
				}
				pendingHeadingPasscode = ""
				continue
			}

			if lk.isEntity {
				lineHadInlineLabel = true
				cleanEntityLabel := CleanDisplayTitle(lk.label)
				blockPrefix := inlineLabel
				if lk.isMultiEnd {
					blockPrefix = multiEntityPrefix[lk.entityID]
				} else if blockPrefix == "" && currentHeading != "" {
					blockPrefix = currentHeading
				}
				if pass == "" && is115Link(lk.url) && inlineLabel == "" && pendingHeadingPasscode != "" {
					pass = pendingHeadingPasscode
					pendingHeadingPasscode = ""
				} else {
					pendingHeadingPasscode = ""
				}
				if combined := mergeED2KBlockHeading(blockPrefix, cleanEntityLabel); combined != "" {
					sameLineHeading = combined
				}
				add(blockPrefix, cleanEntityLabel, lk.url, extra, pass, lk.absOffset)
				continue
			}

			if inlineLabel != "" {
				lineHadInlineLabel = true
			}
			label := inlineLabel
			blockPrefix := ""
			if label == "" {
				if currentHeading != "" {
					label = currentHeading
					blockPrefix = currentHeading
				} else if sameLineHeading != "" {
					label = sameLineHeading
					blockPrefix = sameLineHeading
				}
				if pass == "" && is115Link(lk.url) && pendingHeadingPasscode != "" {
					pass = pendingHeadingPasscode
					pendingHeadingPasscode = ""
				} else {
					pendingHeadingPasscode = ""
				}
			} else {
				if strings.HasPrefix(strings.ToLower(lk.url), "ed2k://") && currentHeading != "" {
					blockPrefix = mergeED2KBlockHeading(currentHeading, label)
				}
				pendingHeadingPasscode = ""
				sameLineHeading = label
			}
			add(blockPrefix, label, lk.url, extra, pass, lk.absOffset)
		}
		if lineHadInlineLabel {
			currentHeading = ""
			pendingHeadingPasscode = ""
		}
	}
	flushED2KGroup()

	slices.SortStableFunc(found, func(a, b located) int { return a.offset - b.offset })
	out := make([]Candidate, 0, len(found))
	for _, row := range found {
		out = append(out, row.candidate)
	}
	return out
}

func extractMagnetDN(raw string) string {
	if !strings.HasPrefix(strings.ToLower(raw), "magnet:?") {
		return ""
	}
	values, err := url.ParseQuery(raw[len("magnet:?"):])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(values.Get("dn"))
}

func hasResourceLink(text string) bool {
	return resourceLinks.MatchString(text)
}

// Fingerprint identifies the same resource across deliveries and URL variants.
func (c Candidate) Fingerprint() string {
	switch c.Kind {
	case "115":
		_, code, _ := ParsePublicShareURL(c.URL)
		if code != "" {
			return "115:" + code
		}
	case "ed2k":
		if strings.Contains(c.URL, "\n") {
			var hashes []string
			for _, line := range strings.Split(c.URL, "\n") {
				fields := strings.Split(strings.TrimSpace(line), "|")
				if len(fields) >= 6 {
					hash, err := hex.DecodeString(fields[4])
					if err == nil && len(hash) == 16 {
						hashes = append(hashes, hex.EncodeToString(hash))
					}
				}
			}
			if len(hashes) > 0 {
				slices.Sort(hashes)
				hashes = slices.Compact(hashes)
				sum := sha256.Sum256([]byte(strings.Join(hashes, ",")))
				return "ed2k-batch:" + hex.EncodeToString(sum[:16])
			}
			return ""
		}
		fields := strings.Split(c.URL, "|")
		if len(fields) >= 6 {
			hash, err := hex.DecodeString(fields[4])
			if err == nil && len(hash) == 16 {
				return "ed2k:" + hex.EncodeToString(hash)
			}
		}
	case "magnet":
		if hash := magnetHash(c.URL); hash != "" {
			return "magnet:" + hash
		}
	}
	return ""
}

func magnetHash(raw string) string {
	if !strings.HasPrefix(strings.ToLower(raw), "magnet:?") || strings.ContainsAny(raw, "\r\n#") {
		return ""
	}
	values, err := url.ParseQuery(raw[len("magnet:?"):])
	if err != nil {
		return ""
	}
	var identity string
	for _, xt := range values["xt"] {
		if !strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
			continue
		}
		value := xt[len("urn:btih:"):]
		var decoded []byte
		if len(value) == 32 {
			decoded, err = base32.StdEncoding.DecodeString(strings.ToUpper(value))
		} else {
			decoded, err = hex.DecodeString(value)
		}
		if err != nil || len(decoded) != 20 {
			return ""
		}
		hash := hex.EncodeToString(decoded)
		if identity != "" && identity != hash {
			return ""
		}
		identity = hash
	}
	return identity
}

func firstMatch(p *regexp.Regexp, text string) string {
	if m := p.FindStringSubmatch(text); len(m) > 1 {
		return m[1]
	}
	return ""
}

func matchesTitle(label string, q resources.Query) bool {
	ids := tmdbLabel.FindAllStringSubmatch(label, -1)
	if q.TMDBID > 0 && len(ids) > 0 {
		for _, id := range ids {
			if id[1] != strconv.Itoa(q.TMDBID) {
				return false
			}
		}
		return true
	}
	if strings.TrimSpace(q.Title) == "" {
		return true
	}
	normalize := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsNumber(r) {
				return unicode.ToLower(r)
			}
			return ' '
		}, s)
	}
	title := strings.Join(strings.Fields(normalize(q.Title)), " ")
	value := strings.Join(strings.Fields(normalize(label)), " ")
	if title == "" {
		return false
	}
	if strings.IndexFunc(title, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		return strings.Contains(strings.ReplaceAll(value, " ", ""), strings.ReplaceAll(title, " ", ""))
	}
	return strings.Contains(" "+value+" ", " "+title+" ")
}

func matchScope(c *Candidate, label string, q resources.Query, allowPack bool) bool {
	fullTV := isFullTVQuery(q)
	season := 0
	explicitSeason := false
	multiSeason := false
	for _, m := range seasonLabel.FindAllStringSubmatch(label, -1) {
		n, _ := strconv.Atoi(m[1] + m[2])
		if n == 0 && m[2] != "" {
			n = chineseSeason(m[2])
		}
		if explicitSeason && n != season {
			if !fullTV {
				return false
			}
			multiSeason = true
			continue
		}
		season, explicitSeason = n, true
	}
	if multiSeason {
		season = 0
		explicitSeason = false
	}
	episodes := []int{}
	episodeText := ongoingLabel.ReplaceAllString(label, " ")
	for _, span := range episodeLabel.FindAllStringIndex(episodeText, -1) {
		if episodeTail.MatchString(episodeText[span[1]:]) {
			if !fullTV {
				return false
			}
			continue
		}
		m := episodeLabel.FindStringSubmatch(episodeText[span[0]:span[1]])
		first, _ := strconv.Atoi(m[1] + m[3])
		last, _ := strconv.Atoi(m[2] + m[4])
		if last == 0 {
			last = first
		}
		if first == 0 || last < first || last-first > 100 {
			if !fullTV {
				return false
			}
			continue
		}
		for ep := first; ep <= last; ep++ {
			episodes = append(episodes, ep)
		}
	}
	if q.MediaType == "movie" {
		return !explicitSeason && !multiSeason && len(episodes) == 0 &&
			!tvLabel.MatchString(label) && !tvSeriesFeature.MatchString(label)
	}
	if q.MediaType == "tv" && movieLabel.MatchString(label) {
		return false
	}
	if fullTV {
		if len(episodes) == 0 {
			c.Through, _ = strconv.Atoi(firstMatch(ongoingLabel, label))
			if c.Through == 0 {
				c.Through, _ = strconv.Atoi(firstMatch(packTotalLabel, label))
			}
		}
		slices.Sort(episodes)
		c.Season, c.Episodes = season, slices.Compact(episodes)
		if explicitSeason {
			c.Scope = fmt.Sprintf("S%02d", season)
			if len(c.Episodes) == 0 {
				c.Scope += " 全季"
			}
			for _, ep := range c.Episodes {
				c.Scope += fmt.Sprintf(" E%02d", ep)
			}
		}
		return true
	}
	pack := packLabel.MatchString(label)
	if !explicitSeason && q.MediaType == "tv" && q.Season == 1 && allowPack && (pack || ongoingLabel.MatchString(label)) {
		season, pack, explicitSeason = 1, true, true
	}
	if (q.SeasonSpecified || q.Season > 0) && season != q.Season {
		return false
	}
	if q.MediaType == "tv" && !explicitSeason {
		return false
	}
	if explicitSeason && len(episodes) == 0 && !pack {
		return false
	}
	if len(episodes) == 0 && explicitSeason && pack {
		c.Through, _ = strconv.Atoi(firstMatch(ongoingLabel, label))
		if c.Through == 0 {
			c.Through, _ = strconv.Atoi(firstMatch(packTotalLabel, label))
		}
	}
	if len(q.Episodes) > 0 {
		if c.Through > 0 && !slices.ContainsFunc(q.Episodes, func(ep int) bool { return ep <= c.Through }) {
			return false
		}
		if len(episodes) == 0 && (!allowPack || !pack) {
			return false
		}
		for _, ep := range episodes {
			if !slices.Contains(q.Episodes, ep) {
				return false
			}
		}
	}
	slices.Sort(episodes)
	c.Season, c.Episodes = season, slices.Compact(episodes)
	if explicitSeason {
		c.Scope = fmt.Sprintf("S%02d", season)
		if len(c.Episodes) == 0 {
			c.Scope += " 全季"
		}
		for _, ep := range c.Episodes {
			c.Scope += fmt.Sprintf(" E%02d", ep)
		}
	}
	return true
}

func chineseSeason(s string) int {
	n := 0
	for _, r := range strings.ReplaceAll(s, "两", "二") {
		if r == '十' {
			n = max(1, n) * 10
			continue
		}
		n += strings.IndexRune("零一二三四五六七八九", r) / 3
	}
	return n
}
