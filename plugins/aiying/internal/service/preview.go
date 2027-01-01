package service

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type PreviewFile struct {
	Name             string `json:"name"`
	SizeBytes        int64  `json:"sizeBytes"`
	SizeText         string `json:"sizeText"`
	Extension        string `json:"extension"`
	IsVideo          bool   `json:"isVideo"`
	Season           int    `json:"season,omitempty"`
	Episode          *int   `json:"episode"`
	DetectedEpisodes []int  `json:"detectedEpisodes"`
	MatchesMissing   bool   `json:"matchesMissing"`
}

type PreviewResult struct {
	Provider               string        `json:"provider"`
	Slug                   string        `json:"slug"`
	FileCount              int           `json:"fileCount"`
	VideoCount             int           `json:"videoCount"`
	TotalBytes             int64         `json:"totalBytes"`
	AllDetectedEpisodes    []int         `json:"allDetectedEpisodes"`
	MatchedMissingEpisodes []int         `json:"matchedMissingEpisodes"`
	MatchedMissingCount    int           `json:"matchedMissingCount"`
	Files                  []PreviewFile `json:"files"`
}

var videoExtensions = map[string]bool{
	"mkv": true, "mp4": true, "avi": true, "mov": true, "wmv": true,
	"flv": true, "webm": true, "m4v": true, "ts": true, "m2ts": true,
	"mpg": true, "mpeg": true, "rmvb": true, "iso": true, "vob": true, "ogm": true,
}

var (
	rePreviewSxxExx = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])S([0-9]{1,2})[ ._-]*E(?:P)?([0-9]{1,3})(?:\s*[-~–—]\s*E?(?:P)?([0-9]{1,3}))?(?:$|[^0-9])`)
	rePreviewNxM    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([0-9]{1,2})x([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?(?:$|[^a-z0-9])`)
	rePreviewEP     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])EP?([0-9]{1,3})(?:\s*[-~–—]\s*EP?([0-9]{1,3}))?(?:$|[^0-9])`)
	rePreviewCN     = regexp.MustCompile(`第\s*([0-9]{1,3})(?:\s*[-~–—]\s*([0-9]{1,3}))?\s*集`)
)

func detectFilenameEpisodes(name string) (season int, episodes []int) {
	addRange := func(first, last int) {
		if last == 0 {
			last = first
		}
		if first <= 0 || last < first || last-first > 100 {
			return
		}
		for ep := first; ep <= last; ep++ {
			episodes = append(episodes, ep)
		}
	}

	if matches := rePreviewSxxExx.FindAllStringSubmatch(name, -1); len(matches) > 0 {
		for _, m := range matches {
			if s, err := strconv.Atoi(m[1]); err == nil && season == 0 {
				season = s
			}
			first, _ := strconv.Atoi(m[2])
			last, _ := strconv.Atoi(m[3])
			addRange(first, last)
		}
	}
	if len(episodes) == 0 {
		if matches := rePreviewNxM.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				s, _ := strconv.Atoi(m[1])
				first, _ := strconv.Atoi(m[2])
				last, _ := strconv.Atoi(m[3])
				// Guard against resolutions like 16x9 or invalid seasons.
				if s < 1 || s > 50 || first < 1 || first > 999 {
					continue
				}
				if season == 0 {
					season = s
				}
				addRange(first, last)
			}
		}
	}
	if len(episodes) == 0 {
		if matches := rePreviewCN.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				first, _ := strconv.Atoi(m[1])
				last, _ := strconv.Atoi(m[2])
				addRange(first, last)
			}
		}
	}
	if len(episodes) == 0 {
		if matches := rePreviewEP.FindAllStringSubmatch(name, -1); len(matches) > 0 {
			for _, m := range matches {
				first, _ := strconv.Atoi(m[1])
				last, _ := strconv.Atoi(m[2])
				addRange(first, last)
			}
		}
	}

	slices.Sort(episodes)
	episodes = slices.Compact(episodes)
	return season, episodes
}

func formatPreviewBytes(size int64) string {
	switch {
	case size >= 1<<40:
		return fmt.Sprintf("%.2f TB", float64(size)/(1<<40))
	case size >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(size)/(1<<30))
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func previewED2K(slug, rawURL string, missingEpisodes []int) PreviewResult {
	missingSet := make(map[int]bool, len(missingEpisodes))
	for _, ep := range missingEpisodes {
		if ep > 0 {
			missingSet[ep] = true
		}
	}

	files := make([]PreviewFile, 0, 4)
	allDetected := make([]int, 0, 8)
	matchedMissing := make([]int, 0, len(missingSet))
	var totalBytes int64
	videoCount := 0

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
		if isVideo {
			videoCount++
		}
		totalBytes += sizeBytes

		season, detected := detectFilenameEpisodes(name)
		if detected == nil {
			detected = []int{}
		}
		var primaryEp *int
		if len(detected) > 0 {
			ep := detected[0]
			primaryEp = &ep
			allDetected = append(allDetected, detected...)
		}
		matchesMissing := false
		for _, ep := range detected {
			if missingSet[ep] {
				matchesMissing = true
				matchedMissing = append(matchedMissing, ep)
			}
		}

		files = append(files, PreviewFile{
			Name:             name,
			SizeBytes:        sizeBytes,
			SizeText:         formatPreviewBytes(sizeBytes),
			Extension:        ext,
			IsVideo:          isVideo,
			Season:           season,
			Episode:          primaryEp,
			DetectedEpisodes: detected,
			MatchesMissing:   matchesMissing,
		})
	}

	// Highlight missing-episode matches first while keeping stable order within groups.
	slices.SortStableFunc(files, func(a, b PreviewFile) int {
		if a.MatchesMissing == b.MatchesMissing {
			return 0
		}
		if a.MatchesMissing {
			return -1
		}
		return 1
	})

	slices.Sort(allDetected)
	allDetected = slices.Compact(allDetected)
	slices.Sort(matchedMissing)
	matchedMissing = slices.Compact(matchedMissing)

	return PreviewResult{
		Provider:               "ed2k",
		Slug:                   slug,
		FileCount:              len(files),
		VideoCount:             videoCount,
		TotalBytes:             totalBytes,
		AllDetectedEpisodes:    allDetected,
		MatchedMissingEpisodes: matchedMissing,
		MatchedMissingCount:    len(matchedMissing),
		Files:                  files,
	}
}
