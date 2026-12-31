package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"dev.09a.aiying/internal/cloud115"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

// fill tries candidates in Bot order. Any indeterminate submission ends the run
// while its database reservations remain available for reconciliation.
func (s *Service) fill(ctx context.Context, cfg config, q resources.Query, tasks []store.Task, episodeScope bool) (dispatchProgress, error, error) {
	var progress dispatchProgress
	candidates, searchErr := s.search.Search(ctx, cfg.telegram(time.Duration(cfg.SearchTimeout)*time.Second), q)
	if len(candidates) == 0 {
		if searchErr == nil {
			searchErr = resources.NoMatch
		}
		return progress, searchErr, nil
	}
	cloud, err := s.cloud(cfg)
	if err != nil {
		return progress, searchErr, err
	}
	remaining := slices.Clone(q.Episodes)
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return progress, ctx.Err(), nil
		}
		fingerprint := candidate.Fingerprint()
		if fingerprint == "" {
			continue
		}
		plan, ok := makePlan(cfg, q, remaining, candidate, episodeScope)
		if !ok {
			continue
		}
		plan, err = cloud.Prepare(ctx, plan)
		if err != nil {
			if errors.Is(err, cloud115.ErrRiskControl) {
				return progress, err, nil
			}
			continue
		}
		selection := intersect(plan.Episodes, remaining)
		if episodeScope && len(selection) == 0 {
			continue
		}
		reservation := store.Transfer{Key: fingerprint, Series: q.SeriesID, Season: plan.Season, Episodes: plan.Episodes}
		for _, task := range tasks {
			if slices.Contains(selection, task.Episode) {
				reservation.Tasks = append(reservation.Tasks, task)
			}
		}
		if err := s.db.ReserveTransfer(ctx, reservation, s.now()); err != nil {
			if !errors.Is(err, store.ErrConflict) {
				return progress, searchErr, err
			}
			status, err := s.db.TransferStatus(ctx, fingerprint)
			if err != nil {
				return progress, searchErr, err
			}
			if status == "pending" {
				progress.uncertain = true
				return progress, searchErr, nil
			}
			continue
		}

		confirmed, submitErr := cloud.Submit(ctx, plan)
		release := cloud115.DefiniteNoSubmit(submitErr)
		save, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		err := s.db.FinishTransfer(save, reservation, confirmed, release, cfg.waitingUntil(s.now()), s.now())
		done()
		if err != nil || (!confirmed && !release) {
			progress.uncertain = true
			return progress, searchErr, err
		}
		if !confirmed {
			if errors.Is(submitErr, cloud115.ErrRiskControl) || errors.Is(submitErr, cloud115.ErrOfflineQuotaExhausted) {
				return progress, submitErr, nil
			}
			continue
		}

		progress.sent = true
		progress.covered = append(progress.covered, selection...)
		remaining = slices.DeleteFunc(remaining, func(ep int) bool { return slices.Contains(selection, ep) })
		progress.complete = q.MediaType == "movie" || (episodeScope && len(remaining) == 0) || (!episodeScope && len(plan.Episodes) == 0)
		if progress.complete || !episodeScope {
			return progress, searchErr, nil
		}
	}
	if searchErr == nil && !progress.sent {
		searchErr = resources.NoMatch
	}
	return progress, searchErr, nil
}

func intersect(a, b []int) []int {
	var matches []int
	for _, num := range a {
		if slices.Contains(b, num) && !slices.Contains(matches, num) {
			matches = append(matches, num)
		}
	}
	return matches
}
