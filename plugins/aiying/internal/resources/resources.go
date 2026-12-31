package resources

import (
	"context"
	"errors"
)

type Query struct {
	Title           string
	MediaType       string
	TMDBID          int
	Year            int
	SeriesID        string
	Season          int
	SeasonSpecified bool
	Episodes        []int
	Limit           int
}

type Code string

func (c Code) Error() string { return string(c) }

func (c Code) IsThrottle() bool {
	return c == RateLimited || c == QuotaExhausted || c == MonthlyQuotaExhausted
}

const (
	Disabled              Code = "disabled"
	Unauthorized          Code = "unauthorized"
	RateLimited           Code = "rate_limited"
	QuotaExhausted        Code = "quota_exhausted"
	MonthlyQuotaExhausted Code = "monthly_quota_exhausted"
	NoMatch               Code = "no_match"
	Timeout               Code = "timeout"
	Failed                Code = "search_failed"
)

var ErrTransferNotStarted = errors.New("transfer not started")

func Reason(err error) Code {
	var code Code
	if errors.As(err, &code) {
		return code
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return Timeout
	}
	return Failed
}
