package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"dev.09a.aiying/internal/aiying"
)

type ResourceTag struct {
	Category string `json:"category"`
	Label    string `json:"label"`
	Tone     string `json:"tone"`
}

type panMeta struct {
	PanType                string
	PanLabel               string
	PanTone                string
	PanHint                string
	SupportedByFbz         bool
	SupportedDeliveryModes []string
	CanPreviewFiles        bool
}

func panMetaForKind(kind string) panMeta {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "115":
		return panMeta{
			PanType:                "115",
			PanLabel:               "115 网盘",
			PanTone:                "info",
			PanHint:                "支持 FBZ 115 转存、拆包补缺与免转存分享",
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"transfer_missing", "transfer_full", "share_missing", "share_full"},
			CanPreviewFiles:        false,
		}
	case "ed2k":
		return panMeta{
			PanType:                "ed2k",
			PanLabel:               "ED2K 离线",
			PanTone:                "warning",
			PanHint:                "支持本地解析文件并提交 115 ED2K 离线下载",
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"offline_ed2k"},
			CanPreviewFiles:        true,
		}
	case "magnet":
		return panMeta{
			PanType:                "magnet",
			PanLabel:               "磁力离线",
			PanTone:                "warning",
			PanHint:                "支持提交 115 磁力离线下载",
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"offline_ed2k"},
			CanPreviewFiles:        false,
		}
	default:
		return panMeta{
			PanType:                "other",
			PanLabel:               "其他资源",
			PanTone:                "subtle",
			PanHint:                "暂不支持 FBZ 自动投递",
			SupportedByFbz:         false,
			SupportedDeliveryModes: []string{},
			CanPreviewFiles:        false,
		}
	}
}

var (
	re8K          = regexp.MustCompile(`(?i)8k|4320p`)
	re4K          = regexp.MustCompile(`(?i)4k`)
	re2160P       = regexp.MustCompile(`(?i)2160p`)
	re1080P       = regexp.MustCompile(`(?i)1080p`)
	re720P        = regexp.MustCompile(`(?i)720p`)
	reDV          = regexp.MustCompile(`(?i)杜比视界|dolby[\s._-]*vision|dovi|dv`)
	reHDR10Plus   = regexp.MustCompile(`(?i)hdr10\+|hdr10plus`)
	reHDR         = regexp.MustCompile(`(?i)hdr(?:10)?`)
	reHLG         = regexp.MustCompile(`(?i)hlg`)
	reRemux       = regexp.MustCompile(`(?i)remux`)
	reDisc        = regexp.MustCompile(`(?i)蓝光原盘|原盘|bdmv|blu[\s._-]*ray[\s._-]*disc|iso`)
	reBluRay      = regexp.MustCompile(`(?i)blu[\s._-]*ray|bdrip|uhd[\s._-]*bd`)
	reWebDL       = regexp.MustCompile(`(?i)web[\s._-]*dl`)
	reWebRip      = regexp.MustCompile(`(?i)web[\s._-]*rip`)
	reAtmos       = regexp.MustCompile(`(?i)杜比全景声|全景声|atmos`)
	reTrueHD      = regexp.MustCompile(`(?i)true[\s._-]*hd`)
	reDTSHD       = regexp.MustCompile(`(?i)dts[\s._-]*hd`)
	reDDP         = regexp.MustCompile(`(?i)ddp(?:5\.1|7\.1)?|eac3|dd\+`)
	reCantonese   = regexp.MustCompile(`国粤双语|国粤|粤国`)
	reSpecialSub  = regexp.MustCompile(`特效字幕|特效`)
	reEmbedSub    = regexp.MustCompile(`内封字幕|内封|封字`)
	reBilingual   = regexp.MustCompile(`中英双语|双语字幕|中英|双语`)
	reSimpTrad    = regexp.MustCompile(`简繁中字|简繁字幕|简繁|繁简`)
	reChineseSub   = regexp.MustCompile(`中文字幕|国语中字|中字|简体|繁体`)
	reNegPrefix    = regexp.MustCompile(`(?i)(?:无|非|不含|不是|不支持|没有|未含|并非|(?:^|[^a-z0-9\r\n])(?:no[ \t]+|non-?[ \t]*|without[ \t]+|not[ \t]+))[ \t:：_-]*$`)
	reOngoingTag   = regexp.MustCompile(`更(?:新)?至\s*(?:第\s*)?([0-9]+)\s*集`)
	reTotalTag     = regexp.MustCompile(`全\s*([0-9]+)\s*集`)
	reStandardSize = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([0-9]+(?:\.[0-9]+)?\s*(?:TiB|GiB|MiB|TB|GB|MB|T|G|M))(?:$|[^a-z0-9])`)
)

func isTagASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hasPositiveTagMatch(text string, re *regexp.Regexp) bool {
	text = aiying.NormalizeHorizontalSpace(text)
	pos := 0
	for pos < len(text) {
		loc := re.FindStringIndex(text[pos:])
		if loc == nil {
			return false
		}
		start := pos + loc[0]
		end := pos + loc[1]
		if end <= start {
			pos = start + 1
			continue
		}
		if isTagASCIIAlphaNum(text[start]) && start > 0 && isTagASCIIAlphaNum(text[start-1]) {
			pos = start + 1
			continue
		}
		if isTagASCIIAlphaNum(text[end-1]) && end < len(text) && isTagASCIIAlphaNum(text[end]) {
			pos = start + 1
			continue
		}
		if re == reHDR && end < len(text) && text[end] == '+' {
			pos = start + 1
			continue
		}
		if reNegPrefix.MatchString(text[:start]) {
			pos = end
			continue
		}
		return true
	}
	return false
}

func extractSizeText(text string) string {
	m := reStandardSize.FindStringSubmatch(text)
	if len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return ""
}

func extractTags(c aiying.Candidate, mediaType string) []ResourceTag {
	rawCombined := strings.Join([]string{
		aiying.NormalizeHorizontalSpace(c.Title),
		aiying.NormalizeHorizontalSpace(c.Size),
		aiying.NormalizeHorizontalSpace(c.RawText),
		aiying.NormalizeHorizontalSpace(c.Quality),
	}, "\n")
	text := strings.Join([]string{
		aiying.StripNegatedTechSpecs(c.Title),
		aiying.StripNegatedTechSpecs(c.Size),
		aiying.StripNegatedTechSpecs(c.RawText),
		aiying.StripNegatedTechSpecs(c.Quality),
	}, "\n")
	tags := make([]ResourceTag, 0, 8)
	seen := map[string]bool{}
	add := func(category, label, tone string) {
		if label != "" && !seen[label] {
			seen[label] = true
			tags = append(tags, ResourceTag{Category: category, Label: label, Tone: tone})
		}
	}

	// 1. Resolution
	switch {
	case hasPositiveTagMatch(text, re8K):
		add("resolution", "8K", "accent")
	case hasPositiveTagMatch(text, re4K):
		add("resolution", "4K", "accent")
	case hasPositiveTagMatch(text, re2160P):
		add("resolution", "2160P", "accent")
	case hasPositiveTagMatch(text, re1080P):
		add("resolution", "1080P", "info")
	case hasPositiveTagMatch(text, re720P):
		add("resolution", "720P", "subtle")
	}

	// 2. Dynamic range
	if hasPositiveTagMatch(text, reDV) {
		add("hdr", "杜比视界", "warning")
	}
	if hasPositiveTagMatch(text, reHDR10Plus) {
		add("hdr", "HDR10+", "warning")
	} else if hasPositiveTagMatch(text, reHDR) {
		add("hdr", "HDR", "warning")
	}
	if hasPositiveTagMatch(text, reHLG) {
		add("hdr", "HLG", "warning")
	}

	// 3. Source / medium
	if hasPositiveTagMatch(text, reRemux) {
		add("source", "REMUX", "info")
	}
	if hasPositiveTagMatch(text, reDisc) {
		add("source", "原盘", "info")
	} else if hasPositiveTagMatch(text, reBluRay) {
		add("source", "BluRay", "info")
	}
	if hasPositiveTagMatch(text, reWebDL) {
		add("source", "WEB-DL", "info")
	} else if hasPositiveTagMatch(text, reWebRip) {
		add("source", "WEBRip", "subtle")
	}

	// 4. Audio
	if hasPositiveTagMatch(text, reAtmos) {
		add("audio", "Atmos", "subtle")
	}
	if hasPositiveTagMatch(text, reTrueHD) {
		add("audio", "TrueHD", "subtle")
	}
	if hasPositiveTagMatch(text, reDTSHD) {
		add("audio", "DTS-HD", "subtle")
	}
	if hasPositiveTagMatch(text, reDDP) {
		add("audio", "DDP", "subtle")
	}
	if hasPositiveTagMatch(text, reCantonese) {
		add("audio", "国粤双语", "subtle")
	}

	// 5. Subtitles
	if hasPositiveTagMatch(text, reChineseSub) {
		add("subtitle", "中字", "success")
	}
	if hasPositiveTagMatch(text, reSimpTrad) {
		add("subtitle", "简繁", "success")
	}
	textWithoutCantonese := reCantonese.ReplaceAllString(text, " ")
	if hasPositiveTagMatch(textWithoutCantonese, reBilingual) {
		add("subtitle", "双语", "success")
	}
	if hasPositiveTagMatch(text, reSpecialSub) {
		add("subtitle", "特效", "success")
	}
	if hasPositiveTagMatch(text, reEmbedSub) {
		add("subtitle", "内封", "success")
	}

	// 6. TV season / episode scope tag
	if mediaType == "tv" {
		if scopeTag := formatTVScopeTag(c, rawCombined); scopeTag != "" {
			add("scope", scopeTag, "info")
		}
	}

	return tags
}

func formatTVScopeTag(c aiying.Candidate, text string) string {
	if c.Season > 0 {
		if len(c.Episodes) == 1 {
			return fmt.Sprintf("S%02dE%02d", c.Season, c.Episodes[0])
		}
		if len(c.Episodes) > 1 {
			return fmt.Sprintf("S%02dE%02d-E%02d", c.Season, c.Episodes[0], c.Episodes[len(c.Episodes)-1])
		}
		if c.Through > 0 {
			if reOngoingTag.MatchString(text) {
				return fmt.Sprintf("S%02d 更至%d集", c.Season, c.Through)
			}
			if reTotalTag.MatchString(text) {
				return fmt.Sprintf("S%02d 全%d集", c.Season, c.Through)
			}
			return fmt.Sprintf("S%02d 更至%d集", c.Season, c.Through)
		}
		return fmt.Sprintf("S%02d 全集", c.Season)
	}
	if len(c.Episodes) == 1 {
		return fmt.Sprintf("E%02d", c.Episodes[0])
	}
	if len(c.Episodes) > 1 {
		return fmt.Sprintf("E%02d-E%02d", c.Episodes[0], c.Episodes[len(c.Episodes)-1])
	}
	if c.Through > 0 {
		if reOngoingTag.MatchString(text) {
			return fmt.Sprintf("更至%d集", c.Through)
		}
		if reTotalTag.MatchString(text) {
			return fmt.Sprintf("全%d集", c.Through)
		}
		return fmt.Sprintf("更至%d集", c.Through)
	}
	return ""
}

func scoreItem(panType string, tags []ResourceTag) int {
	score := 0
	switch panType {
	case "115":
		score += 1000
	case "ed2k":
		score += 500
	case "magnet":
		score += 100
	}
	subBonus := 0
	for _, tag := range tags {
		switch tag.Label {
		case "8K":
			score += 50
		case "4K", "2160P":
			score += 40
		case "1080P":
			score += 20
		case "720P":
			score += 5
		case "杜比视界":
			score += 15
		case "HDR10+":
			score += 12
		case "HDR":
			score += 10
		case "HLG":
			score += 5
		case "REMUX":
			score += 12
		case "原盘":
			score += 10
		case "BluRay":
			score += 8
		case "WEB-DL":
			score += 6
		case "WEBRip":
			score += 3
		case "Atmos":
			score += 5
		case "TrueHD", "DTS-HD":
			score += 4
		case "国粤双语":
			score += 3
		case "DDP":
			score += 2
		case "中字", "简繁", "双语", "特效", "内封":
			if subBonus < 10 {
				subBonus += 5
			}
		}
	}
	return score + subBonus
}

func makeSlug(mediaType string, tmdbID int, c aiying.Candidate) string {
	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	rawURL := strings.TrimSpace(c.URL)
	accessCode := strings.TrimSpace(c.Password)
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	payload := fmt.Sprintf("k=%d:%s|u=%d:%s|p=%d:%s|m=%d:%s|id=%d",
		len(kind), kind,
		len(rawURL), rawURL,
		len(accessCode), accessCode,
		len(mt), mt,
		tmdbID,
	)
	sum := sha256.Sum256([]byte(payload))
	slugKind := kind
	if slugKind == "" {
		slugKind = "res"
	}
	return fmt.Sprintf("aiying-%s-%s", slugKind, hex.EncodeToString(sum[:12]))
}

func buildFullURL(panType, rawURL, accessCode string) string {
	rawURL = strings.TrimSpace(rawURL)
	accessCode = strings.TrimSpace(accessCode)
	if panType != "115" || accessCode == "" {
		return rawURL
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("password", accessCode)
	u.RawQuery = q.Encode()
	return u.String()
}
