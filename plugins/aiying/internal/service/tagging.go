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

type panMeta struct {
	PanType                string
	PanLabel               string
	PanTone                string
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
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"transfer_missing", "transfer_full", "share_missing", "share_full"},
			CanPreviewFiles:        false,
		}
	case "ed2k":
		return panMeta{
			PanType:                "ed2k",
			PanLabel:               "ED2K 离线",
			PanTone:                "warning",
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"offline_ed2k"},
			CanPreviewFiles:        true,
		}
	case "magnet":
		return panMeta{
			PanType:                "magnet",
			PanLabel:               "磁力离线",
			PanTone:                "warning",
			SupportedByFbz:         true,
			SupportedDeliveryModes: []string{"offline_ed2k"},
			CanPreviewFiles:        false,
		}
	default:
		return panMeta{
			PanType:                "other",
			PanLabel:               "其他资源",
			PanTone:                "neutral",
			SupportedByFbz:         false,
			SupportedDeliveryModes: []string{},
			CanPreviewFiles:        false,
		}
	}
}

var (
	re8K         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:8k|4320p)(?:$|[^a-z0-9])`)
	re4K         = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])4k(?:$|[^a-z0-9])`)
	re2160P      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])2160p(?:$|[^a-z0-9])`)
	re1080P      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])1080p(?:$|[^a-z0-9])`)
	re720P       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])720p(?:$|[^a-z0-9])`)
	reDV         = regexp.MustCompile(`(?i)杜比视界|dolby[\s._-]*vision|(?:^|[^a-z0-9])(?:dv|dovi)(?:$|[^a-z0-9])`)
	reHDR10Plus  = regexp.MustCompile(`(?i)hdr10\+|hdr10plus`)
	reHDR        = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])hdr(?:10)?(?:$|[^a-z0-9])`)
	reHLG        = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])hlg(?:$|[^a-z0-9])`)
	reRemux      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])remux(?:$|[^a-z0-9])`)
	reDisc       = regexp.MustCompile(`(?i)原盘|bdmv|blu[\s._-]*ray[\s._-]*disc|(?:^|[^a-z0-9])iso(?:$|[^a-z0-9])`)
	reBluRay     = regexp.MustCompile(`(?i)blu[\s._-]*ray|(?:^|[^a-z0-9])(?:bdrip|uhd[\s._-]*bd)(?:$|[^a-z0-9])`)
	reWebDL      = regexp.MustCompile(`(?i)web[\s._-]*dl`)
	reWebRip     = regexp.MustCompile(`(?i)web[\s._-]*rip`)
	reAtmos      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])atmos(?:$|[^a-z0-9])|全景声`)
	reTrueHD     = regexp.MustCompile(`(?i)true[\s._-]*hd`)
	reDTSHD      = regexp.MustCompile(`(?i)dts[\s._-]*hd`)
	reDDP        = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:ddp(?:5\.1|7\.1)?|eac3|dd\+)(?:$|[^a-z0-9])`)
	reCantonese  = regexp.MustCompile(`国粤双语|国粤|粤国`)
	reSpecialSub = regexp.MustCompile(`特效字幕|特效`)
	reEmbedSub   = regexp.MustCompile(`内封|封字`)
	reBilingual  = regexp.MustCompile(`中英双语|双语字幕|中英|双语`)
	reSimpTrad   = regexp.MustCompile(`简繁|繁简`)
	reChineseSub = regexp.MustCompile(`中字|中文字幕|国语中字|简体|繁体`)
	reOngoingTag = regexp.MustCompile(`更(?:新)?至\s*(?:第\s*)?([0-9]+)\s*集`)
	reTotalTag   = regexp.MustCompile(`全\s*([0-9]+)\s*集`)
)

func extractTags(c aiying.Candidate, mediaType string) []string {
	text := strings.TrimSpace(c.Title + " " + c.RawText + " " + c.Quality)
	tags := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(tag string) {
		if tag != "" && !seen[tag] {
			seen[tag] = true
			tags = append(tags, tag)
		}
	}

	// 1. Resolution
	switch {
	case re8K.MatchString(text):
		add("8K")
	case re4K.MatchString(text):
		add("4K")
	case re2160P.MatchString(text):
		add("2160P")
	case re1080P.MatchString(text):
		add("1080P")
	case re720P.MatchString(text):
		add("720P")
	}

	// 2. Dynamic range
	if reDV.MatchString(text) {
		add("杜比视界")
	}
	if reHDR10Plus.MatchString(text) {
		add("HDR10+")
	} else if reHDR.MatchString(text) {
		add("HDR")
	}
	if reHLG.MatchString(text) {
		add("HLG")
	}

	// 3. Source / medium
	if reRemux.MatchString(text) {
		add("REMUX")
	}
	if reDisc.MatchString(text) {
		add("原盘")
	} else if reBluRay.MatchString(text) {
		add("BluRay")
	}
	if reWebDL.MatchString(text) {
		add("WEB-DL")
	} else if reWebRip.MatchString(text) {
		add("WEBRip")
	}

	// 4. Audio
	if reAtmos.MatchString(text) {
		add("Atmos")
	}
	if reTrueHD.MatchString(text) {
		add("TrueHD")
	}
	if reDTSHD.MatchString(text) {
		add("DTS-HD")
	}
	if reDDP.MatchString(text) {
		add("DDP")
	}
	if reCantonese.MatchString(text) {
		add("国粤双语")
	}

	// 5. Subtitles
	if reChineseSub.MatchString(text) {
		add("中字")
	}
	if reSimpTrad.MatchString(text) {
		add("简繁")
	}
	textWithoutCantonese := reCantonese.ReplaceAllString(text, " ")
	if reBilingual.MatchString(textWithoutCantonese) {
		add("双语")
	}
	if reSpecialSub.MatchString(text) {
		add("特效")
	}
	if reEmbedSub.MatchString(text) {
		add("内封")
	}

	// 6. TV season / episode scope tag
	if mediaType == "tv" {
		if scopeTag := formatTVScopeTag(c, text); scopeTag != "" {
			add(scopeTag)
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

func scoreItem(panType string, tags []string) int {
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
		switch tag {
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
	identity := c.Fingerprint()
	if identity == "" {
		identity = c.Kind + ":" + c.URL
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%s", mediaType, tmdbID, identity)))
	kind := c.Kind
	if kind == "" {
		kind = "res"
	}
	return fmt.Sprintf("aiying-%s-%s", kind, hex.EncodeToString(sum[:8]))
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
