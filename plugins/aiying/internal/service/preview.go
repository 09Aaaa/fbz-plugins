package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dev.09a.aiying/internal/share115"
)

const (
	maxPreviewSeason         = 99
	maxPreviewEpisode        = 999
	maxPreviewRangeSpan      = 24
	maxMissingEpisodeEntries = 2000
)

type PreviewFile struct {
	Index          int      `json:"index"`
	FileID         *string  `json:"fileId"`
	Name           string   `json:"name"`
	Path           string   `json:"path"`
	Size           int64    `json:"size"`
	Extension      string   `json:"extension"`
	SHA1           *string  `json:"sha1"`
	IsVideo        bool     `json:"isVideo"`
	IsSubtitle     bool     `json:"isSubtitle"`
	Episodes       []string `json:"episodes"`
	HitEpisodes    []string `json:"hitEpisodes"`
	MatchesMissing bool     `json:"matchesMissing"`
}

type PreviewResult struct {
	Provider               string        `json:"provider"`
	ShareTitle             string        `json:"shareTitle"`
	ShareState             *int          `json:"shareState"`
	ShareStateLabel        string        `json:"shareStateLabel"`
	ResultType             string        `json:"resultType"`
	ValidateStatus         *string       `json:"validateStatus"`
	ValidateMessage        *string       `json:"validateMessage"`
	FileCount              int           `json:"fileCount"`
	VideoCount             int           `json:"videoCount"`
	TotalBytes             int64         `json:"totalBytes"`
	AllDetectedEpisodes    []string      `json:"allDetectedEpisodes"`
	MatchedMissingEpisodes []string      `json:"matchedMissingEpisodes"`
	MatchedMissingCount    int           `json:"matchedMissingCount"`
	Files                  []PreviewFile `json:"files"`
}

var videoExtensions = map[string]bool{
	"mkv": true, "mp4": true, "avi": true, "mov": true, "wmv": true,
	"flv": true, "webm": true, "m4v": true, "ts": true, "m2ts": true,
	"mpg": true, "mpeg": true, "rmvb": true, "iso": true, "vob": true, "ogm": true,
}

var subtitleExtensions = map[string]bool{
	"srt": true, "ass": true, "ssa": true, "sub": true, "idx": true,
	"vtt": true, "sup": true, "smi": true, "lrc": true, "pgs": true,
}

var (
	reCoreSxxExx         = regexp.MustCompile(`(?i)(S([0-9]{1,2})[ ._-]*E(?:P)?([0-9]{1,3})(?:v[0-9]+)?)(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3})(?:v[0-9]+)?)?`)
	reCoreNxM            = regexp.MustCompile(`(?i)(([0-9]{1,2})x([0-9]{1,3}))(?:\s*[-~–—]\s*([0-9]{1,3}))?`)
	reCoreExplicitSeason = regexp.MustCompile(`(?i)S([0-9]{1,2})|Season[\s._-]*([0-9]{1,2})|第\s*([0-9]{1,2}|[零一二两三四五六七八九十]+)\s*季`)
	reCoreEP             = regexp.MustCompile(`(?i)(EP?([0-9]{1,3})(?:v[0-9]+)?)(?:\s*[-~–—]\s*EP?([0-9]{1,3})(?:v[0-9]+)?)?`)
	reCoreCN             = regexp.MustCompile(`第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
	rePureEpisodeStem    = regexp.MustCompile(`^[\[\(【（]?\s*([0-9]{1,3})(?:v[0-9]+)?(?:\s*[-~–—]\s*([0-9]{1,3})(?:v[0-9]+)?)?\s*[\]\)】）]?$`)
	reLeadingEpisodeStem = regexp.MustCompile(`^[\[\(【（]?\s*([0-9]{1,3})(?:v[0-9]+)?(?:\s*[-~–—]\s*([0-9]{1,3})(?:v[0-9]+)?)?\s*[\]\)】）]?(?:([\s._-]+)(.+))?$`)
	reDecimalSuffix      = regexp.MustCompile(`^[0-9]{1,2}(?:$|[^0-9])`)
	reStrictSxxExx       = regexp.MustCompile(`(?i)^S([0-9]{1,2})[ ._-]*E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?$`)
	reStrictNxM          = regexp.MustCompile(`(?i)^([0-9]{1,2})x([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?$`)
	reEpisodeKeySort     = regexp.MustCompile(`^S([0-9]+)E([0-9]+)$`)
)

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hasRightBoundary(s string, end int) bool {
	return end >= len(s) || !isASCIIAlphaNum(s[end])
}

func hasLeftBoundary(s string, start int) bool {
	return start <= 0 || !isASCIIAlphaNum(s[start-1])
}

func formatEpisodeKey(season, episode int) string {
	return fmt.Sprintf("S%02dE%02d", season, episode)
}

func sortEpisodeKeys(keys []string) []string {
	if len(keys) == 0 {
		return []string{}
	}
	parsePair := func(k string) (int, int) {
		m := reEpisodeKeySort.FindStringSubmatch(k)
		if len(m) != 3 {
			return 0, 0
		}
		s, _ := strconv.Atoi(m[1])
		e, _ := strconv.Atoi(m[2])
		return s, e
	}
	slices.SortFunc(keys, func(a, b string) int {
		sa, ea := parsePair(a)
		sb, eb := parsePair(b)
		if sa != sb {
			return sa - sb
		}
		if ea != eb {
			return ea - eb
		}
		return strings.Compare(a, b)
	})
	return slices.Compact(keys)
}

func parseChineseSeasonNumber(s string) (int, bool) {
	if n, err := strconv.Atoi(s); err == nil {
		if n >= 0 && n <= maxPreviewSeason {
			return n, true
		}
		return 0, false
	}
	if s == "" {
		return 0, false
	}
	if s == "零" {
		return 0, true
	}
	n := 0
	for _, r := range strings.ReplaceAll(s, "两", "二") {
		if r == '十' {
			if n == 0 {
				n = 10
			} else {
				n *= 10
			}
			continue
		}
		idx := strings.IndexRune("零一二三四五六七八九", r)
		if idx < 0 {
			return 0, false
		}
		n += idx / 3
	}
	if n < 0 || n > maxPreviewSeason {
		return 0, false
	}
	return n, true
}

type seasonMarker struct {
	pos    int
	season int
}

func extractExplicitFilenameSeasons(name string) []seasonMarker {
	var markers []seasonMarker
	pos := 0
	for pos < len(name) {
		loc := reCoreExplicitSeason.FindStringSubmatchIndex(name[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := pos + loc[1]
		isChinese := loc[6] >= 0 && loc[7] > loc[6]
		if !isChinese && (!hasLeftBoundary(name, start) || !hasRightBoundary(name, end)) {
			pos = start + 1
			continue
		}
		var season int
		var ok bool
		if loc[2] >= 0 && loc[3] > loc[2] {
			n, err := strconv.Atoi(name[pos+loc[2] : pos+loc[3]])
			season, ok = n, err == nil && n >= 0 && n <= maxPreviewSeason
		} else if loc[4] >= 0 && loc[5] > loc[4] {
			n, err := strconv.Atoi(name[pos+loc[4] : pos+loc[5]])
			season, ok = n, err == nil && n >= 0 && n <= maxPreviewSeason
		} else if isChinese {
			season, ok = parseChineseSeasonNumber(name[pos+loc[6] : pos+loc[7]])
		}
		if ok {
			markers = append(markers, seasonMarker{pos: start, season: season})
		}
		pos = end
	}
	return markers
}

func seasonBeforePos(markers []seasonMarker, pos, fallback int) int {
	season := fallback
	for _, mk := range markers {
		if mk.pos < pos {
			season = mk.season
		} else {
			break
		}
	}
	return season
}

// parseMissingEpisodes accepts all three FBZ missingEpisodes shapes with strict
// season/episode bounds (0<=season<=99, 1<=episode<=999, range<=24, total<=2000):
// 1. string array ("S01E03", "S00E03", "s1e3", "1x03", "S01E03-E05")
// 2. object array ({ season, episode } / { seasonNumber, episodeNumber }, honoring explicit season: 0)
// 3. integer array ([3, 5] -> defaults to season 1 or explicit payload.season)
func parseMissingEpisodes(raw json.RawMessage, defaultSeason *flexInt) (map[string]bool, error) {
	// Always validate explicit defaultSeason even when missingEpisodes is omitted or null.
	fallbackSeason := 1
	if defaultSeason != nil {
		fallbackSeason = int(*defaultSeason)
		if fallbackSeason < 0 || fallbackSeason > maxPreviewSeason {
			return nil, errors.New("season 参数超出有效范围")
		}
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]bool{}, nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, errors.New("missingEpisodes 必须为数组")
	}
	if len(elems) > maxMissingEpisodeEntries {
		return nil, errors.New("missingEpisodes 条目数超过上限")
	}

	result := make(map[string]bool, len(elems))
	addRange := func(season, first, last int, hasLast bool) error {
		if !hasLast {
			last = first
		}
		if season < 0 || season > maxPreviewSeason || first < 1 || first > maxPreviewEpisode || last < first || last > maxPreviewEpisode {
			return errors.New("missingEpisodes 包含无效季集范围")
		}
		count := last - first + 1
		if count < 1 || count > maxPreviewRangeSpan {
			return errors.New("missingEpisodes 单次集号区间跨度超过上限")
		}
		if len(result)+count > maxMissingEpisodeEntries {
			return errors.New("missingEpisodes 展开后条目数超过上限")
		}
		for i := 0; i < count; i++ {
			result[formatEpisodeKey(season, first+i)] = true
		}
		return nil
	}

	for _, elem := range elems {
		et := bytes.TrimSpace(elem)
		if len(et) == 0 || bytes.Equal(et, []byte("null")) {
			continue
		}
		switch et[0] {
		case '"':
			var s string
			if err := json.Unmarshal(et, &s); err != nil {
				return nil, errors.New("missingEpisodes 字符串格式无效")
			}
			s = strings.TrimSpace(s)
			if m := reStrictSxxExx.FindStringSubmatch(s); len(m) > 0 {
				sn, err1 := strconv.Atoi(m[1])
				first, err2 := strconv.Atoi(m[2])
				hasLast := m[3] != ""
				last := 0
				var err3 error
				if hasLast {
					last, err3 = strconv.Atoi(m[3])
				}
				if err1 != nil || err2 != nil || err3 != nil {
					return nil, errors.New("missingEpisodes 季集数值无效")
				}
				if err := addRange(sn, first, last, hasLast); err != nil {
					return nil, err
				}
			} else if m := reStrictNxM.FindStringSubmatch(s); len(m) > 0 {
				sn, err1 := strconv.Atoi(m[1])
				first, err2 := strconv.Atoi(m[2])
				hasLast := m[3] != ""
				last := 0
				var err3 error
				if hasLast {
					last, err3 = strconv.Atoi(m[3])
				}
				if err1 != nil || err2 != nil || err3 != nil {
					return nil, errors.New("missingEpisodes 季集数值无效")
				}
				if err := addRange(sn, first, last, hasLast); err != nil {
					return nil, err
				}
			} else if ep, err := strconv.Atoi(s); err == nil && ep >= 1 && ep <= maxPreviewEpisode {
				if err := addRange(fallbackSeason, ep, ep, true); err != nil {
					return nil, err
				}
			} else {
				return nil, errors.New("missingEpisodes 包含无法解析的集号字符串")
			}
		case '{':
			var obj struct {
				Season        *flexInt `json:"season"`
				Episode       *flexInt `json:"episode"`
				SeasonNumber  *flexInt `json:"seasonNumber"`
				EpisodeNumber *flexInt `json:"episodeNumber"`
			}
			if err := json.Unmarshal(et, &obj); err != nil {
				return nil, errors.New("missingEpisodes 对象格式无效")
			}
			if obj.Season != nil && obj.SeasonNumber != nil && *obj.Season != *obj.SeasonNumber {
				return nil, errors.New("missingEpisodes 对象 season 与 seasonNumber 不一致")
			}
			if obj.Episode != nil && obj.EpisodeNumber != nil && *obj.Episode != *obj.EpisodeNumber {
				return nil, errors.New("missingEpisodes 对象 episode 与 episodeNumber 不一致")
			}
			sn := fallbackSeason
			if obj.Season != nil {
				sn = int(*obj.Season)
			} else if obj.SeasonNumber != nil {
				sn = int(*obj.SeasonNumber)
			}
			var ep int
			if obj.Episode != nil {
				ep = int(*obj.Episode)
			} else if obj.EpisodeNumber != nil {
				ep = int(*obj.EpisodeNumber)
			} else {
				return nil, errors.New("missingEpisodes 对象缺少有效 episode")
			}
			if err := addRange(sn, ep, ep, true); err != nil {
				return nil, err
			}
		default:
			var ep int
			if err := json.Unmarshal(et, &ep); err != nil || ep < 1 || ep > maxPreviewEpisode {
				return nil, errors.New("missingEpisodes 包含无效元素")
			}
			if err := addRange(fallbackSeason, ep, ep, true); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func detectFilenameEpisodeKeys(name string, defaultSeason int) []string {
	if defaultSeason < 0 || defaultSeason > maxPreviewSeason {
		defaultSeason = 1
	}
	var keys []string
	addRange := func(season, first, last int, hasLast bool) {
		if !hasLast {
			last = first
		}
		if season < 0 || season > maxPreviewSeason || first < 1 || first > maxPreviewEpisode || last < first || last > maxPreviewEpisode {
			return
		}
		count := last - first + 1
		if count < 1 || count > maxPreviewRangeSpan {
			return
		}
		for i := 0; i < count; i++ {
			keys = append(keys, formatEpisodeKey(season, first+i))
		}
	}

	scanSeasonEpisode := func(re *regexp.Regexp) {
		pos := 0
		for pos < len(name) {
			loc := re.FindStringSubmatchIndex(name[pos:])
			if loc == nil {
				break
			}
			start := pos + loc[0]
			fullEnd := pos + loc[1]
			if !hasLeftBoundary(name, start) {
				pos = start + 1
				continue
			}
			baseEnd := pos + loc[3]
			sn, errS := strconv.Atoi(name[pos+loc[4] : pos+loc[5]])
			first, errF := strconv.Atoi(name[pos+loc[6] : pos+loc[7]])

			if loc[8] >= 0 && loc[9] > loc[8] {
				if hasRightBoundary(name, fullEnd) {
					last, errL := strconv.Atoi(name[pos+loc[8] : pos+loc[9]])
					if errS == nil && errF == nil && errL == nil {
						addRange(sn, first, last, true)
					}
					pos = fullEnd
					continue
				}
				if hasRightBoundary(name, baseEnd) {
					if errS == nil && errF == nil {
						addRange(sn, first, 0, false)
					}
					pos = baseEnd
					continue
				}
				pos = start + 1
				continue
			}

			if !hasRightBoundary(name, fullEnd) {
				pos = start + 1
				continue
			}
			if errS == nil && errF == nil {
				addRange(sn, first, 0, false)
			}
			pos = fullEnd
		}
	}

	scanSeasonEpisode(reCoreSxxExx)
	if len(keys) == 0 {
		scanSeasonEpisode(reCoreNxM)
	}
	if len(keys) == 0 {
		markers := extractExplicitFilenameSeasons(name)
		for pos := 0; pos < len(name); {
			loc := reCoreCN.FindStringSubmatchIndex(name[pos:])
			if loc == nil {
				break
			}
			start := pos + loc[0]
			end := pos + loc[1]
			epSeason := seasonBeforePos(markers, start, defaultSeason)
			first, err1 := strconv.Atoi(name[pos+loc[2] : pos+loc[3]])
			hasLast := loc[4] >= 0 && loc[5] > loc[4]
			last := 0
			var err2 error
			if hasLast {
				last, err2 = strconv.Atoi(name[pos+loc[4] : pos+loc[5]])
			}
			if err1 == nil && err2 == nil {
				addRange(epSeason, first, last, hasLast)
			}
			pos = end
		}
		if len(keys) == 0 {
			for pos := 0; pos < len(name); {
				loc := reCoreEP.FindStringSubmatchIndex(name[pos:])
				if loc == nil {
					break
				}
				start := pos + loc[0]
				fullEnd := pos + loc[1]
				if !hasLeftBoundary(name, start) {
					pos = start + 1
					continue
				}
				epSeason := seasonBeforePos(markers, start, defaultSeason)
				baseEnd := pos + loc[3]
				first, errF := strconv.Atoi(name[pos+loc[4] : pos+loc[5]])

				if loc[6] >= 0 && loc[7] > loc[6] {
					if hasRightBoundary(name, fullEnd) {
						last, errL := strconv.Atoi(name[pos+loc[6] : pos+loc[7]])
						if errF == nil && errL == nil {
							addRange(epSeason, first, last, true)
						}
						pos = fullEnd
						continue
					}
					if hasRightBoundary(name, baseEnd) {
						if errF == nil {
							addRange(epSeason, first, 0, false)
						}
						pos = baseEnd
						continue
					}
					pos = start + 1
					continue
				}

				if !hasRightBoundary(name, fullEnd) {
					pos = start + 1
					continue
				}
				if errF == nil {
					addRange(epSeason, first, 0, false)
				}
				pos = fullEnd
			}
		}
	}

	return sortEpisodeKeys(keys)
}

func previewED2K(shareTitle, rawURL string, missingSet map[string]bool, defaultSeason int) PreviewResult {
	files := make([]PreviewFile, 0, 4)
	allDetected := make([]string, 0, 8)
	matchedMissing := make([]string, 0, len(missingSet))
	var totalBytes int64
	videoCount := 0
	origIdx := 0

	for _, line := range strings.Split(rawURL, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "ed2k://|file|") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) < 6 {
			continue
		}
		name, err := url.PathUnescape(fields[2])
		if err != nil || strings.TrimSpace(name) == "" {
			continue
		}
		sizeBytes, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil || sizeBytes < 0 {
			continue
		}
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
		isVideo := videoExtensions[ext]
		isSubtitle := subtitleExtensions[ext]
		if isVideo {
			videoCount++
		}
		totalBytes += sizeBytes

		detected := detectFilenameEpisodeKeys(name, defaultSeason)
		allDetected = append(allDetected, detected...)
		hitEpisodes := make([]string, 0, len(detected))
		for _, key := range detected {
			if missingSet[key] {
				hitEpisodes = append(hitEpisodes, key)
				matchedMissing = append(matchedMissing, key)
			}
		}

		files = append(files, PreviewFile{
			Index:          origIdx,
			FileID:         nil,
			Name:           name,
			Path:           name,
			Size:           sizeBytes,
			Extension:      ext,
			SHA1:           nil, // Never populate with ED2K MD4.
			IsVideo:        isVideo,
			IsSubtitle:     isSubtitle,
			Episodes:       detected,
			HitEpisodes:    hitEpisodes,
			MatchesMissing: len(hitEpisodes) > 0,
		})
		origIdx++
	}

	// Highlight missing-episode matches first while preserving original 0-based index on each entry.
	slices.SortStableFunc(files, func(a, b PreviewFile) int {
		if a.MatchesMissing == b.MatchesMissing {
			return 0
		}
		if a.MatchesMissing {
			return -1
		}
		return 1
	})

	allDetected = sortEpisodeKeys(allDetected)
	matchedMissing = sortEpisodeKeys(matchedMissing)

	return PreviewResult{
		Provider:               "ed2k",
		ShareTitle:             shareTitle,
		ShareState:             nil,
		ShareStateLabel:        "",
		ResultType:             "files",
		ValidateStatus:         nil,
		ValidateMessage:        nil,
		FileCount:              len(files),
		VideoCount:             videoCount,
		TotalBytes:             totalBytes,
		AllDetectedEpisodes:    allDetected,
		MatchedMissingEpisodes: matchedMissing,
		MatchedMissingCount:    len(matchedMissing),
		Files:                  files,
	}
}

func extractDirectorySeason(dir string) (int, bool) {
	if strings.TrimSpace(dir) == "" {
		return 0, false
	}
	norm := strings.ReplaceAll(dir, "\\", "/")
	parts := strings.Split(norm, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if markers := extractExplicitFilenameSeasons(seg); len(markers) > 0 {
			return markers[len(markers)-1].season, true
		}
	}
	return 0, false
}

// detectPathEpisodeKeys extends detectFilenameEpisodeKeys to support parent
// directories carrying explicit season numbers paired with bare or EP/CN
// episode filenames (e.g. "Season 2/05.mkv", "S02/EP05.mkv", "第2季/第05集.mkv").
func detectPathEpisodeKeys(filePath string, defaultSeason int) []string {
	if defaultSeason < 0 || defaultSeason > maxPreviewSeason {
		defaultSeason = 1
	}
	norm := strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/")
	dir := ""
	baseName := norm
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		dir = norm[:idx]
		baseName = norm[idx+1:]
	}

	effectiveSeason := defaultSeason
	hasDirSeason := false
	if dirSeason, ok := extractDirectorySeason(dir); ok {
		effectiveSeason = dirSeason
		hasDirSeason = true
	}

	if keys := detectFilenameEpisodeKeys(baseName, effectiveSeason); len(keys) > 0 {
		return keys
	}

	stem := strings.TrimSpace(strings.TrimSuffix(baseName, path.Ext(baseName)))
	if stem == "" {
		return []string{}
	}

	parseRange := func(firstStr, lastStr string) []string {
		first, err1 := strconv.Atoi(firstStr)
		if err1 != nil || first < 1 || first > maxPreviewEpisode {
			return []string{}
		}
		last := first
		if lastStr != "" {
			v, err2 := strconv.Atoi(lastStr)
			if err2 != nil || v < first || v > maxPreviewEpisode {
				return []string{}
			}
			last = v
		}
		count := last - first + 1
		if count < 1 || count > maxPreviewRangeSpan {
			return []string{}
		}
		out := make([]string, 0, count)
		for ep := first; ep <= last; ep++ {
			out = append(out, formatEpisodeKey(effectiveSeason, ep))
		}
		return sortEpisodeKeys(out)
	}

	if m := rePureEpisodeStem.FindStringSubmatch(stem); len(m) > 0 {
		return parseRange(m[1], m[2])
	}
	if hasDirSeason {
		if m := reLeadingEpisodeStem.FindStringSubmatch(stem); len(m) > 0 {
			sep := m[3]
			rest := m[4]
			// Avoid matching audio/version decimals such as "5.1" or "2.0".
			if sep == "." && reDecimalSuffix.MatchString(rest) {
				return []string{}
			}
			return parseRange(m[1], m[2])
		}
	}
	return []string{}
}

func preview115(
	shareTitle string,
	shareState int,
	shareStateLabel string,
	validateStatus string,
	validateMessage string,
	rawFiles []share115.File,
	missingSet map[string]bool,
	defaultSeason int,
) PreviewResult {
	files := make([]PreviewFile, 0, len(rawFiles))
	allDetected := make([]string, 0, len(rawFiles))
	matchedMissing := make([]string, 0, len(missingSet))
	var totalBytes int64
	videoCount := 0

	for _, rf := range rawFiles {
		name := strings.TrimSpace(rf.Name)
		if name == "" {
			continue
		}
		filePath := strings.TrimSpace(rf.Path)
		if filePath == "" {
			filePath = name
		}
		ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rf.Extension), "."))
		if ext == "" {
			ext = strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		}
		size := rf.Size
		if size < 0 {
			size = 0
		}
		isVideo := videoExtensions[ext]
		isSubtitle := subtitleExtensions[ext]
		if isVideo {
			videoCount++
		}
		totalBytes += size

		var fileID *string
		if id := strings.TrimSpace(rf.FileID); id != "" {
			fileID = &id
		}
		var sha1Ptr *string
		if h := strings.ToLower(strings.TrimSpace(rf.SHA1)); h != "" {
			sha1Ptr = &h
		}

		detected := []string{}
		if isVideo || isSubtitle {
			detected = detectPathEpisodeKeys(filePath, defaultSeason)
		}
		if len(detected) > 0 {
			allDetected = append(allDetected, detected...)
		}
		hitEpisodes := make([]string, 0, len(detected))
		for _, key := range detected {
			if missingSet[key] {
				hitEpisodes = append(hitEpisodes, key)
				matchedMissing = append(matchedMissing, key)
			}
		}

		files = append(files, PreviewFile{
			FileID:         fileID,
			Name:           name,
			Path:           filePath,
			Size:           size,
			Extension:      ext,
			SHA1:           sha1Ptr,
			IsVideo:        isVideo,
			IsSubtitle:     isSubtitle,
			Episodes:       detected,
			HitEpisodes:    hitEpisodes,
			MatchesMissing: len(hitEpisodes) > 0,
		})
	}

	// Sort: matchesMissing DESC, isVideo DESC, path ASC, then assign 0-based index.
	slices.SortStableFunc(files, func(a, b PreviewFile) int {
		if a.MatchesMissing != b.MatchesMissing {
			if a.MatchesMissing {
				return -1
			}
			return 1
		}
		if a.IsVideo != b.IsVideo {
			if a.IsVideo {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	for i := range files {
		files[i].Index = i
	}

	allDetected = sortEpisodeKeys(allDetected)
	matchedMissing = sortEpisodeKeys(matchedMissing)

	ss := shareState
	var vs *string
	if strings.TrimSpace(validateStatus) != "" {
		v := strings.TrimSpace(validateStatus)
		vs = &v
	}
	var vm *string
	if strings.TrimSpace(validateMessage) != "" {
		v := strings.TrimSpace(validateMessage)
		vm = &v
	}

	return PreviewResult{
		Provider:               "115",
		ShareTitle:             shareTitle,
		ShareState:             &ss,
		ShareStateLabel:        shareStateLabel,
		ResultType:             "files",
		ValidateStatus:         vs,
		ValidateMessage:        vm,
		FileCount:              len(files),
		VideoCount:             videoCount,
		TotalBytes:             totalBytes,
		AllDetectedEpisodes:    allDetected,
		MatchedMissingEpisodes: matchedMissing,
		MatchedMissingCount:    len(matchedMissing),
		Files:                  files,
	}
}
