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
	shareLink       = regexp.MustCompile(`(?i)(?:https?://)?(?:www\.)?(?:115\.com|115cdn\.com|anxia\.com)/s/[a-z0-9_-]+(?:\?[^\s<>"'\x60，。；【】]*)?`)
	ed2kLink        = regexp.MustCompile(`(?i)ed2k://\|file\|[^|\r\n]+\|[0-9]+\|[a-f0-9]{32}(?:\|h=[a-z2-7]{32})?\|/[^\s<>\x60，。；【】]*`)
	magnetLink      = regexp.MustCompile(`(?i)magnet:\?[^\s<>"'\x60，。；【】]+`)
	resourceLinks   = regexp.MustCompile(shareLink.String() + "|" + ed2kLink.String() + "|" + magnetLink.String())
	passcode        = regexp.MustCompile(`(?i)(?:提取码|访问码|密码|password)\s*[:：=]?\s*([a-z0-9_-]{1,32})`)
	passcodeStrip   = regexp.MustCompile(`(?i)[\s(（\[【,，;；|/-]*(?:提取码|访问码|密码|password)\s*[:：=]?\s*[a-z0-9_-]{1,32}[)）\]】]*`)
	tmdbLabel       = regexp.MustCompile(`(?i)(?:tmdb(?:[ _-]*id)?[\s_:#=-]*|themoviedb\.org/(?:tv|movie)/)([0-9]+)`)
	seasonLabel     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,2})(?:\b|E|[^a-z0-9])|第\s*([0-9]{1,2}|[一二两三四五六七八九十]+)\s*季`)
	episodeTail     = regexp.MustCompile(`(?i)^E(?:P)?[0-9]|^[0-9]`)
	episodeLabel    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:S[0-9]{1,2}[ ._-]*)?E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?|第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
	packTotalLabel  = regexp.MustCompile(`全\s*([0-9]+)\s*集`)
	packLabel       = regexp.MustCompile(`(?i)全集|全季|整季|完结|complete(?:\s+season)?|全\s*[0-9]+\s*集`)
	ongoingLabel    = regexp.MustCompile(`更(?:新)?至\s*(?:第\s*)?([0-9]+)\s*集|热更`)
	tvSeriesFeature = regexp.MustCompile(`(?i)全\s*[0-9]+\s*集|更(?:新)?至\s*(?:第\s*)?[0-9]+\s*集|全集|全季|整季|热更|complete\s+season`)
	qualityLabel    = regexp.MustCompile(`(?i)2160p|1080p|720p|4K|8K|remux`)
	sizeLabel       = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*(?:[TGM](?:i?B)?)\b`)
	unsafeSearch    = regexp.MustCompile(`(?i)://|(?:115\.com|115cdn\.com|anxia\.com)\s*/|^[/!@]`)
	movieLabel      = regexp.MustCompile(`(?i)[\[【]\s*(?:[^\s\]】]{0,12}电影|movie|film)\s*[\]】]`)
	tvLabel         = regexp.MustCompile(`(?i)[\[【]\s*(?:电视剧|剧集|连续剧|短剧|国产剧|美剧|韩剧|日剧|动漫|综艺|tv)\s*[\]】]`)
)

// CleanDisplayTitle strips any embedded passcode snippets from a display title
// so share passwords are never exposed in search card headings or classification.
func CleanDisplayTitle(title string) string {
	cleaned := passcodeStrip.ReplaceAllString(title, " ")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return strings.Trim(cleaned, " -|/:：,，;；")
}

func extractPasscode(text string) string {
	code := firstMatch(passcode, text)
	if code == "" || !publicSharePasscode.MatchString(code) {
		return ""
	}
	return code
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

// splitLeadingPasscode splits a passcode that immediately follows link j in the
// gap before link j+1, returning the consumed passcode slice for link j and the
// remaining label text for link j+1.
func splitLeadingPasscode(gap string) (consumed string, rest string, ok bool) {
	loc := passcode.FindStringSubmatchIndex(gap)
	if loc == nil {
		return "", gap, false
	}
	before := gap[:loc[0]]
	if strings.TrimFunc(before, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) != "" {
		return "", gap, false
	}
	splitAt := loc[1]
	for splitAt < len(gap) {
		r, size := utf8.DecodeRuneInString(gap[splitAt:])
		if r == ')' || r == '）' || r == ']' || r == '】' {
			splitAt += size
			continue
		}
		break
	}
	return strings.TrimSpace(gap[:splitAt]), strings.TrimSpace(strings.TrimLeft(gap[splitAt:], " ,，;；|-/")), true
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

type anchoredLink struct {
	start, end int
	isEntity   bool
	url        string
	label      string
	startLine  int
	endLine    int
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
			if c.Password == "" {
				c.Password = extractPasscode(label + " " + extra)
			}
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

	// Collect all anchored entities AND plain-text URLs so same-line gaps between any
	// combination of hidden entities and plain URLs are sliced exclusively once.
	var anchoredEntities []anchoredLink
	var unanchoredEntities []Entity
	entityEndsOnLine := map[int]bool{}
	allLinksOnEndLine := map[int][]anchoredLink{}
	allLinksOnStartLine := map[int][]anchoredLink{}

	for _, e := range m.Entities {
		if e.Label == "" || e.Label == e.URL {
			continue
		}
		start := e.Offset
		end := start + len(e.Label)
		if start >= 0 && end >= start && end <= len(m.Text) && m.Text[start:end] == e.Label {
			sl := lineIndexAt(start)
			el := lineIndexAt(end)
			if sl >= 0 && el >= 0 {
				al := anchoredLink{start: start, end: end, isEntity: true, url: e.URL, label: e.Label, startLine: sl, endLine: el}
				anchoredEntities = append(anchoredEntities, al)
				entityEndsOnLine[el] = true
				allLinksOnEndLine[el] = append(allLinksOnEndLine[el], al)
				allLinksOnStartLine[sl] = append(allLinksOnStartLine[sl], al)
				continue
			}
		}
		unanchoredEntities = append(unanchoredEntities, e)
	}

	// Also register plain-text URL spans per line for unified same-line boundary slicing.
	plainSpansByLine := make([][][]int, len(lines))
	for i, line := range lines {
		links := resourceLinks.FindAllStringIndex(line, -1)
		for _, span := range links {
			if span[0] > 0 && strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-@/", rune(line[span[0]-1])) {
				continue
			}
			plainSpansByLine[i] = append(plainSpansByLine[i], span)
			al := anchoredLink{
				start: lineStarts[i] + span[0], end: lineStarts[i] + span[1],
				isEntity: false, url: line[span[0]:span[1]], startLine: i, endLine: i,
			}
			allLinksOnEndLine[i] = append(allLinksOnEndLine[i], al)
			allLinksOnStartLine[i] = append(allLinksOnStartLine[i], al)
		}
	}

	for li := range allLinksOnEndLine {
		slices.SortFunc(allLinksOnEndLine[li], func(a, b anchoredLink) int {
			if a.start != b.start {
				return a.start - b.start
			}
			return a.end - b.end
		})
	}
	for li := range allLinksOnStartLine {
		slices.SortFunc(allLinksOnStartLine[li], func(a, b anchoredLink) int {
			if a.start != b.start {
				return a.start - b.start
			}
			return a.end - b.end
		})
	}

	// Track byte ranges of gaps consumed by anchored entities so subsequent plain URLs
	// on the same line never re-consume an entity's passcode.
	consumedEntityEndOffset := map[int]int{} // plainLinkAbsStart -> adjustedLabelStartAbsOffset

	slices.SortStableFunc(anchoredEntities, func(a, b anchoredLink) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})

	for _, ae := range anchoredEntities {
		blockPrefix := ""
		extra := ""

		// Determine prefix exclusively from the previous link on startLine (or start of startLine).
		prefixStart := lineStarts[ae.startLine]
		for _, other := range allLinksOnEndLine[ae.startLine] {
			if other.end <= ae.start && other.end > prefixStart {
				prefixStart = other.end
			}
		}
		if prefixStart < ae.start && prefixStart >= lineStarts[ae.startLine] && ae.start <= lineEnds[ae.startLine] {
			rawPrefix := m.Text[prefixStart:ae.start]
			// If a previous link on the same line ended right before this gap, strip any leading passcode belonging to it.
			if prefixStart > lineStarts[ae.startLine] {
				if _, rest, ok := splitLeadingPasscode(rawPrefix); ok {
					rawPrefix = rest
				}
			}
			sameLinePrefix := strings.TrimSpace(rawPrefix)
			if sameLinePrefix != "" && !hasResourceLink(sameLinePrefix) && !isPasscodeOnlyLine(sameLinePrefix) {
				blockPrefix = CleanDisplayTitle(sameLinePrefix)
			}
		} else if prefixStart == lineStarts[ae.startLine] && ae.startLine > 0 && !entityEndsOnLine[ae.startLine-1] &&
			!consumedPasscodeLines[ae.startLine-1] && !isPasscodeOnlyLine(lines[ae.startLine-1]) {
			prev := strings.TrimSpace(lines[ae.startLine-1])
			if prev != "" && !hasResourceLink(prev) {
				blockPrefix = CleanDisplayTitle(prev)
			}
		}

		// Determine exclusive trailing region [ae.end, nextLinkStartOrLineEnd) on ae.endLine.
		nextStart := lineEnds[ae.endLine]
		hasNextOnLine := false
		var nextLink anchoredLink
		for _, other := range allLinksOnStartLine[ae.endLine] {
			if other.start >= ae.end && other.start < nextStart {
				nextStart = other.start
				hasNextOnLine = true
				nextLink = other
			}
		}
		if ae.end >= lineStarts[ae.endLine] && ae.end <= nextStart && nextStart <= lineEnds[ae.endLine] {
			gap := m.Text[ae.end:nextStart]
			if hasNextOnLine {
				if is115Link(ae.url) {
					if consumed, _, ok := splitLeadingPasscode(gap); ok {
						extra = consumed
						if !nextLink.isEntity {
							// Mark passcode portion consumed so the following plain URL does not re-consume it.
							consumedEntityEndOffset[nextLink.start] = ae.end + len(gap) - len(strings.TrimLeft(gap[strings.Index(gap, consumed)+len(consumed):], " )）]】"))
						}
					}
				}
			} else {
				if !hasResourceLink(gap) {
					extra = strings.TrimSpace(gap)
				}
				if is115Link(ae.url) && ae.endLine+1 < len(lines) && !consumedPasscodeLines[ae.endLine+1] &&
					isPasscodeOnlyLine(lines[ae.endLine+1]) {
					extra = strings.TrimSpace(extra + " " + lines[ae.endLine+1])
					consumedPasscodeLines[ae.endLine+1] = true
				}
			}
		}
		add(blockPrefix, ae.label, ae.url, extra, "", ae.start)
	}

	for _, e := range unanchoredEntities {
		add("", e.Label, e.URL, "", "", e.Offset)
	}

	offset := 0
	var ed2kGroup []parsedED2K
	var ed2kHeading string
	var ed2kOffset int
	ed2kBlockActive := false
	ed2kBlockHeading := ""
	currentHeading := ""
	pendingHeadingPasscode := ""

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

	for i, line := range lines {
		validSpans := plainSpansByLine[i]
		if len(validSpans) == 0 {
			resetED2KBlock()
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || consumedPasscodeLines[i] || isPasscodeOnlyLine(trimmed) || entityEndsOnLine[i] {
				currentHeading = ""
				pendingHeadingPasscode = ""
			} else {
				// Always strip passcodes from inheritable headings; keep any one-shot heading passcode separate.
				pendingHeadingPasscode = extractPasscode(trimmed)
				currentHeading = CleanDisplayTitle(trimmed)
			}
			offset += len(line) + 1
			continue
		}

		lineHasOnlyED2K := true
		for _, span := range validSpans {
			if !strings.HasPrefix(strings.ToLower(line[span[0]:span[1]]), "ed2k://") {
				lineHasOnlyED2K = false
				break
			}
		}
		if !lineHasOnlyED2K {
			resetED2KBlock()
		}

		// Pre-split labels and extras across multiple plain links on the same line so passcodes
		// between link j and link j+1 belong exclusively to link j and never leak into link j+1.
		nLinks := len(validSpans)
		linkLabels := make([]string, nLinks)
		linkExtras := make([]string, nLinks)

		// If an anchored entity earlier on this line consumed a passcode before plain link 0,
		// start plain link 0's label after that consumed passcode so the passcode is never re-read.
		label0Start := 0
		firstPlainAbsStart := lineStarts[i] + validSpans[0][0]
		if adjAbs, ok := consumedEntityEndOffset[firstPlainAbsStart]; ok && adjAbs >= lineStarts[i] && adjAbs <= firstPlainAbsStart {
			label0Start = adjAbs - lineStarts[i]
		}
		linkLabels[0] = strings.TrimSpace(line[label0Start:validSpans[0][0]])
		for j := 0; j < nLinks-1; j++ {
			rawLink := line[validSpans[j][0]:validSpans[j][1]]
			gap := line[validSpans[j][1]:validSpans[j+1][0]]
			if is115Link(rawLink) {
				if consumed, rest, ok := splitLeadingPasscode(gap); ok {
					linkExtras[j] = consumed
					linkLabels[j+1] = rest
					continue
				}
			}
			linkLabels[j+1] = strings.TrimSpace(gap)
		}
		// Bound last plain link's trailing text by any anchored entity starting after it on the same line.
		lastPlainAbsEnd := lineStarts[i] + validSpans[nLinks-1][1]
		lastExtraEnd := len(line)
		hasEntityAfterLast := false
		for _, other := range allLinksOnStartLine[i] {
			if other.isEntity && other.start >= lastPlainAbsEnd && other.start-lineStarts[i] < lastExtraEnd {
				lastExtraEnd = other.start - lineStarts[i]
				hasEntityAfterLast = true
			}
		}
		lastGap := line[validSpans[nLinks-1][1]:lastExtraEnd]
		if hasEntityAfterLast {
			if is115Link(line[validSpans[nLinks-1][0]:validSpans[nLinks-1][1]]) {
				if consumed, _, ok := splitLeadingPasscode(lastGap); ok {
					linkExtras[nLinks-1] = consumed
				}
			}
		} else {
			linkExtras[nLinks-1] = strings.TrimSpace(lastGap)
		}

		lineHadInlineLabel := false
		for j, span := range validSpans {
			rawLink := line[span[0]:span[1]]
			isED2K := strings.HasPrefix(strings.ToLower(rawLink), "ed2k://")
			inlineLabel := linkLabels[j]
			if inlineLabel != "" {
				lineHadInlineLabel = true
			}

			extra := linkExtras[j]
			if j == nLinks-1 && !hasEntityAfterLast && is115Link(rawLink) && i+1 < len(lines) && !consumedPasscodeLines[i+1] &&
				isPasscodeOnlyLine(lines[i+1]) {
				extra = strings.TrimSpace(extra + " " + lines[i+1])
				consumedPasscodeLines[i+1] = true
			}

			if isED2K && lineHasOnlyED2K {
				// Save block-level ed2kBlockHeading BEFORE filtering the first ED2K link so
				// subsequent bare ED2K lines always inherit the block heading even if link 1 is rejected.
				if j == 0 && inlineLabel != "" {
					flushED2KGroup()
					ed2kBlockActive = true
					ed2kBlockHeading = CleanDisplayTitle(inlineLabel)
				} else if !ed2kBlockActive {
					ed2kBlockActive = true
					ed2kBlockHeading = CleanDisplayTitle(currentHeading)
				}
				pendingHeadingPasscode = ""
				effLabel := inlineLabel
				if effLabel == "" {
					effLabel = ed2kBlockHeading
				}
				if c, sz, hash, ok := buildCandidate(ed2kBlockHeading, effLabel, rawLink, extra, ""); ok {
					if len(ed2kGroup) == 0 {
						ed2kHeading = ed2kBlockHeading
						ed2kOffset = offset + span[0]
					}
					ed2kGroup = append(ed2kGroup, parsedED2K{candidate: c, sizeBytes: sz, hash: hash})
				}
				continue
			}

			label := inlineLabel
			blockPrefix := ""
			explicitPass := ""
			if label == "" {
				if currentHeading != "" {
					label = currentHeading
					blockPrefix = currentHeading
				}
				if is115Link(rawLink) && pendingHeadingPasscode != "" {
					// Consume heading passcode at most ONCE for the first bare 115 link.
					explicitPass = pendingHeadingPasscode
					pendingHeadingPasscode = ""
				} else {
					pendingHeadingPasscode = ""
				}
			} else {
				pendingHeadingPasscode = ""
			}
			add(blockPrefix, label, rawLink, extra, explicitPass, offset+span[0])
		}
		if lineHadInlineLabel {
			currentHeading = ""
			pendingHeadingPasscode = ""
		}
		offset += len(line) + 1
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
