package service

import (
	"slices"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/cloud115"
	"dev.09a.aiying/internal/resources"
)

func makePlan(cfg config, q resources.Query, remaining []int, candidate aiying.Candidate, episodeScope bool) (cloud115.Plan, bool) {
	if q.MediaType == "tv" && (q.SeasonSpecified || q.Season > 0) && candidate.Season != q.Season {
		return cloud115.Plan{}, false
	}
	title := q.Title
	if title == "" {
		title = candidate.Title
	}
	plan := cloud115.Plan{Target: cfg.Target, MediaType: q.MediaType, Title: title, Year: q.Year, TMDBID: q.TMDBID,
		Season: candidate.Season, Episodes: candidate.Episodes, Category: cfg.Category, Anchor: cfg.Anchor}

	if episodeScope {
		if len(candidate.Episodes) > 0 {
			if len(intersect(candidate.Episodes, remaining)) != len(candidate.Episodes) {
				return plan, false
			}
		} else {
			if !cfg.AllowPack || candidate.Kind != "115" {
				return plan, false
			}
			plan.Episodes = slices.DeleteFunc(slices.Clone(remaining), func(ep int) bool {
				return candidate.Through > 0 && ep > candidate.Through
			})
			if len(plan.Episodes) == 0 {
				return plan, false
			}
		}
	} else if q.MediaType == "tv" {
		if len(candidate.Episodes) != 0 || candidate.Kind != "115" {
			return plan, false
		}
	}
	switch candidate.Kind {
	case "115":
		plan.ShareURL, plan.Passcode = candidate.URL, candidate.Password
		// Pack labels do not prove episode coverage. Validate actual file IDs even when
		// filtering of explicitly named single episodes is disabled.
		plan.SelectEpisodes = episodeScope && (cfg.Filter || len(candidate.Episodes) != 1)
	case "ed2k", "magnet":
		if cfg.OfflineDryRun || (candidate.Kind == "ed2k" && !cfg.ED2K) || (candidate.Kind == "magnet" && !cfg.Magnet) ||
			(q.MediaType == "tv" && len(candidate.Episodes) == 0) {
			return plan, false
		}
		plan.OfflineURL = candidate.URL
		if cfg.OfflineTarget != "" {
			plan.Target = cfg.OfflineTarget
		}
	default:
		return plan, false
	}
	return plan, true
}
