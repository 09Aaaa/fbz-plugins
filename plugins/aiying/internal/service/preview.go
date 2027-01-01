package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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
	ShareState             *string       `json:"shareState"`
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
	rePreviewSxxExx  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,2})[ ._-]*E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?(?:$|[^0-9])`)
	rePreviewNxM     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([0-9]{1,2})x([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?(?:$|[^a-z0-9])`)
	rePreviewEP      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])EP?([0-9]{1,3})(?:\s*[-~–—]\s*EP?([0-9]{1,3}))?(?:$|[^0-9])`)
	rePreviewCN      = regexp.MustCompile(`第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
	reStrictSxxExx   = regexp.MustCompile(`(?i)^S([0-9]{1,2})[ ._-]*E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?$`)
	reStrictNxM      = regexp.MustCompile(`(?i)^([0-9]{1,2})x([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?$`)
	reEpisodeKeySort = regexp.MustCompile(`^S([0-9]+)E([0-9]+)$`)
)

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

// parseMissingEpisodes accepts all three FBZ missingEpisodes shapes:
// 1. string array ("S01E03", "s1e3", "1x03", "S01E03-E05")
// 2. object array ({ season, episode } / { seasonNumber, episodeNumber })
// 3. integer array ([3, 5] -> defaults to season 1 or payload.season)
func parseMissingEpisodes(raw json.RawMessage, defaultSeason int) (map[string]bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]bool{}, nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, errors.New("missingEpisodes 必须为数组")
	}
	if defaultSeason <= 0 {
		defaultSeason = 1
	}
	result := make(map[string]bool, len(elems))
	addRange := func(season, first, last int) error {
		if last == 0 {
			last = first
		}
		if season < 0 || season > 99 || first <= 0 || last < first || last-first > 100 {
			return errors.New("missingEpisodes 包含无效季集范围")
		}
		for ep := first; ep <= last; ep++ {
			result[formatEpisodeKey(season, ep)] = true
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
				sn, _ := strconv.Atoi(m[1])
				first, _ := strconv.Atoi(m[2])
				last, _ := strconv.Atoi(m[3])
				if err := addRange(sn, first, last); err != nil {
					return nil, err
				}
			} else if m := reStrictNxM.FindStringSubmatch(s); len(m) > 0 {
				sn, _ := strconv.Atoi(m[1])
				first, _ := strconv.Atoi(m[2])
				last, _ := strconv.Atoi(m[3])
				if err := addRange(sn, first, last); err != nil {
					return nil, err
				}
			} else if ep, err := strconv.Atoi(s); err == nil && ep > 0 {
				if err := addRange(defaultSeason, ep, ep); err != nil {
					return nil, err
				}
			} else {
				return nil, errors.New("missingEpisodes 包含无法解析的集号字符串")
			}
		case '{':
			var obj struct {
				Season        flexInt `json:"season"`
				Episode       flexInt `json:"episode"`
				SeasonNumber  flexInt `json:"seasonNumber"`
				EpisodeNumber flexInt `json:"episodeNumber"`
			}
			if err := json.Unmarshal(et, &obj); err != nil {
				return nil, errors.New("missingEpisodes 对象格式无效")
			}
			sn := int(obj.Season)
			if sn == 0 {
				sn = int(obj.SeasonNumber)
			}
			if sn == 0 {
				sn = defaultSeason
			}
			ep := int(obj.Episode)
			if ep == 0 {
				ep = int(obj.EpisodeNumber)
			}
			if ep <= 0 {
				return nil, errors.New("missingEpisodes 对象缺少有效 episode")
			}
			if err := addRange(sn, ep, ep); err != nil {
				return nil, err
			}
		default:
			var ep int
			if err := json.Unmarshal(et, &ep); err != nil || ep <= 0 {
				return nil, errors.New("missingEpisodes 包含无效元素")
			}
			if err := addRange(defaultSeason, ep, ep); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

func detectFilenameEpisodeKeys(name string, defaultSeason int) []string {
	if defaultSeason <= 0 {
		defaultSeason = 1
	}
	var keys []string
	addRange := func(season, first, last int) {
		if last == 0 {
			last = first
		}
		if season < 0 || season > 99 || first <= 0 || last < first || last-first > 100 {
			return
		}
		for ep := first; ep <= last; ep++ {
			keys = append(keys, formatEpisodeKey(season, ep))
		}
	}

	if matches := rePreviewSxxExx.FindAllStringSubmatch(name, -1); len(matches) > 0 {
		for _, m := range matches {
			sn, _ := strconv.Atoi(m[1])
			first, _ := strconv.Atoi(m[2])
			last, _ := strconv.Atoi(m[3])
			addRange(sn, first, last)
		}
	}
	if len(keys) == 0 {
		if matches := rePreviewNxM.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				sn, _ := strconv.Atoi(m[1])
				first, _ := strconv.Atoi(m[2])
				last, _ := strconv.Atoi(m[3])
				if sn < 1 || sn > 50 || first < 1 || first > 999 {
					continue
				}
				addRange(sn, first, last)
			}
		}
	}
	if len(keys) == 0 {
		if matches := rePreviewCN.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				first, _ := strconv.Atoi(m[1])
				last, _ := strconv.Atoi(m[2])
				addRange(defaultSeason, first, last)
			}
		}
	}
	if len(keys) == 0 {
		if matches := rePreviewEP.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				first, _ := strconv.Atoi(m[1])
				last, _ := strconv.Atoi(m[2])
				addRange(defaultSeason, first, last)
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
