package cloud115

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"dev.09a.aiying/internal/resources"
)

var errBeforeSubmit = errors.New("115 submission was not started")

type directoryClient interface {
	ListFolders(context.Context, string) ([]Folder, error)
	CreateFolder(context.Context, string, string) (string, error)
	IsDirStrictlyEmpty(context.Context, string) (bool, error)
	SafeDelete(context.Context, DeleteRequest) (*DeleteResult, error)
}

type TransferClient interface {
	directoryClient
	ShareSelector
	TransferShare(context.Context, TransferShareRequest) (*TransferShareResult, error)
	CreateOfflineTask(context.Context, OfflineTaskRequest) (*OfflineTaskResult, error)
}

type TransferService struct {
	client   TransferClient
	mu       sync.Mutex
	dirs     map[folder]cacheEntry
	inflight map[folder]*folderCall
}

type folder struct{ parent, name string }
type cacheEntry struct {
	cid     string
	expires time.Time
}
type folderCall struct {
	done chan struct{}
	cid  string
	err  error
}

func NewTransferService(client TransferClient) *TransferService {
	return &TransferService{client: client, dirs: map[folder]cacheEntry{}, inflight: map[folder]*folderCall{}}
}

type Plan struct {
	ShareURL          string
	Passcode          string
	OfflineURL        string
	Target            string
	MediaType         string
	Title             string
	Year              int
	TMDBID            int
	Season            int
	Episodes          []int
	Category          bool
	Anchor            bool
	SelectEpisodes    bool
	NeedsSeasonFolder bool
	FileIDs           []string
}

// Prepare performs read-only selection before any reservation or directory mutation.
func (s *TransferService) Prepare(ctx context.Context, plan Plan) (Plan, error) {
	if !plan.SelectEpisodes {
		return plan, nil
	}
	match, err := SelectShareEpisodeFileIDs(ctx, s.client, plan.ShareURL, plan.Passcode, plan.Season, plan.Episodes)
	if err != nil {
		return Plan{}, errors.Join(resources.ErrTransferNotStarted, err)
	}
	if match.EmptyMatch || match.FallbackWholeShare || len(match.FileIDs) == 0 || len(match.MatchedEpisodes) == 0 {
		return Plan{}, ErrShareMissingTargetEpisodes
	}
	plan.FileIDs, plan.Episodes, plan.NeedsSeasonFolder = match.FileIDs, match.MatchedEpisodes, match.NeedsSeasonFolder
	return plan, nil
}

func (s *TransferService) Submit(ctx context.Context, plan Plan) (bool, error) {
	target := plan.Target
	type createdDir struct{ parent, cid, name string }
	var created []createdDir
	resolve := func(name string, rollback bool) error {
		if name == "" {
			return nil
		}
		cid, isNew, err := s.folderCID(ctx, target, name)
		if err != nil {
			return errors.Join(errBeforeSubmit, err)
		}
		if isNew && rollback {
			created = append(created, createdDir{target, cid, name})
		}
		target = cid
		return nil
	}
	cleanup := func() {
		for i := len(created) - 1; i >= 0; i-- {
			dir := created[i]
			if empty, err := s.client.IsDirStrictlyEmpty(ctx, dir.cid); err == nil && empty {
				deleted, err := s.client.SafeDelete(ctx, DeleteRequest{ParentCID: dir.parent, FileIDs: []string{dir.cid}})
				if err == nil && deleted != nil && deleted.OK {
					s.mu.Lock()
					delete(s.dirs, folder{dir.parent, dir.name})
					s.mu.Unlock()
				}
			}
		}
	}

	if plan.Category {
		category := "电影"
		if plan.MediaType == "tv" {
			category = "剧集"
		}
		if err := resolve(category, false); err != nil {
			return false, err
		}
	}
	if plan.Anchor {
		if err := resolve(FormatTMDBFolderName(plan.Title, plan.Year, plan.TMDBID), true); err != nil {
			if ctx.Err() == nil {
				cleanup()
			}
			return false, err
		}
	}
	if plan.NeedsSeasonFolder {
		if err := resolve("Season "+strconv.Itoa(plan.Season), true); err != nil {
			if ctx.Err() == nil {
				cleanup()
			}
			return false, err
		}
	}

	var confirmed bool
	var err error
	if plan.OfflineURL != "" {
		var receipt *OfflineTaskResult
		receipt, err = s.client.CreateOfflineTask(ctx, OfflineTaskRequest{URL: plan.OfflineURL, TargetCID: target})
		confirmed = receipt != nil && receipt.OK && !receipt.DryRun
	} else {
		var receipt *TransferShareResult
		receipt, err = s.client.TransferShare(ctx, TransferShareRequest{
			ShareURL: plan.ShareURL, ReceiveCode: plan.Passcode, TargetCID: target, FileIDs: plan.FileIDs,
		})
		confirmed = receipt != nil && receipt.Confirmed && !receipt.DryRun
	}
	if err != nil && ctx.Err() == nil && DefiniteNoSubmit(err) {
		cleanup()
	}
	return confirmed && err == nil, err
}

func DefiniteNoSubmit(err error) bool {
	if err == nil || errors.Is(err, ErrOfflineTaskAlreadyExists) {
		return false
	}
	// A request-not-sent sentinel is authoritative even if its cause was cancellation.
	if errors.Is(err, ErrShareReceiveNotStarted) || errors.Is(err, ErrOfflineRequestNotSent) || errors.Is(err, errBeforeSubmit) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return false
	}
	if errors.Is(err, resources.ErrTransferNotStarted) || errors.Is(err, ErrOfflineNotSubmitted) ||
		errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrInvalidArgument) || errors.Is(err, ErrDryRun) {
		return true
	}
	var upstream *APIError
	if errors.As(err, &upstream) && upstream.Path == "/share/receive" {
		switch upstream.StatusCode {
		case http.StatusOK, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
			http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusTooManyRequests:
			return true
		}
	}
	return false
}

func (s *TransferService) folderCID(ctx context.Context, parent, name string) (cid string, created bool, err error) {
	key := folder{parent, name}
	s.mu.Lock()
	if entry, ok := s.dirs[key]; ok && time.Now().Before(entry.expires) {
		s.mu.Unlock()
		return entry.cid, false, nil
	}
	if p := s.inflight[key]; p != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-p.done:
			return p.cid, false, p.err
		}
	}
	p := &folderCall{done: make(chan struct{})}
	s.inflight[key] = p
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err == nil {
			if len(s.dirs) >= 1024 {
				for k := range s.dirs {
					delete(s.dirs, k)
					if len(s.dirs) < 1024 {
						break
					}
				}
			}
			s.dirs[key] = cacheEntry{cid: cid, expires: time.Now().Add(5 * time.Minute)}
		}
		p.cid, p.err = cid, err
		delete(s.inflight, key)
		close(p.done)
	}()

	folders, err := s.client.ListFolders(ctx, parent)
	if err != nil {
		return "", false, err
	}
	for _, child := range folders {
		if child.Name == name && child.CID != "" {
			return child.CID, false, nil
		}
	}
	cid, err = s.client.CreateFolder(ctx, name, parent)
	if err == nil && strings.TrimSpace(cid) == "" {
		err = errors.New("115 did not confirm directory creation")
	}
	return cid, err == nil, err
}

func FormatTMDBFolderName(title string, year, tmdbID int) string {
	if tmdbID <= 0 {
		return ""
	}
	title = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("/\\:*?\"<>|", r) {
			return ' '
		}
		return r
	}, title)
	title = strings.Trim(strings.Join(strings.Fields(title), " "), " .")
	if title == "" {
		return ""
	}
	if chars := []rune(title); len(chars) > 80 {
		title = strings.TrimSpace(string(chars[:80]))
	}
	if year >= 1000 && year <= 9999 {
		title += " (" + strconv.Itoa(year) + ")"
	}
	return title + " {tmdbid=" + strconv.Itoa(tmdbID) + "}"
}
