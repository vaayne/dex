package pluginhost

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/vaayne/dex/internal/event"
)

const (
	githubReviewOrigin = "https://api.github.com"
	maxReviewDiff      = 64 << 10
)

var (
	errReviewScope = errors.New("the review event does not match an active GitHub Source")
	errReviewDiff  = errors.New("GitHub did not return a verifiable diff for the reported PR revision")
	reviewRepo     = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9_.-]+$`)
	reviewSHA      = regexp.MustCompile(`^[0-9A-Fa-f]{40}$`)
)

type reviewPull struct {
	Number int64  `json:"number"`
	State  string `json:"state"`
	Head   struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		SHA  string `json:"sha"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// ReadReviewDiff reads the event selected by the native Event Research tool.
// The caller authorizes the Event ID against the initiating report.
func (s *Service) ReadReviewDiff(ctx context.Context, botID, sourceID, eventID string) (string, error) {
	if s == nil {
		return "", errReviewScope
	}
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	state, err := s.q.GetSourceState(ctx, sourceID)
	pkg, builtin := s.builtins["github"]
	if err != nil || !builtin || state.Source.BotID != botID || state.Source.PluginName != "github" || state.Source.Mode == "collect" ||
		state.Digest != pkg.view.Digest || pkg.view.Manifest.Sources == nil {
		return "", errReviewScope
	}
	row, err := s.q.GetEvent(ctx, eventID)
	if err != nil || !row.SourceID.Valid || row.SourceID.String != sourceID || row.Namespace != "source:"+sourceID ||
		row.EventType != "pull_request.review_requested" || !reviewSHA.MatchString(row.Revision) {
		return "", errReviewScope
	}
	var objects []event.Object
	if json.Unmarshal([]byte(row.Objects), &objects) != nil || len(objects) != 1 || objects[0].Type != "pull_request" {
		return "", errReviewScope
	}
	key := objects[0].Key
	number, err := strconv.ParseInt(key, 10, 64)
	if err != nil || number <= 0 || strconv.FormatInt(number, 10) != key {
		return "", errReviewScope
	}
	in, err := s.prepare(ctx, state, pkg.view.Manifest)
	if err != nil {
		return "", errReviewScope
	}
	repo, _ := in.config["repository"].(string)
	_, repoName, _ := strings.Cut(repo, "/")
	// The stored link binds the old Event to its repository if the Source config changes.
	// Use only the validated config to build the API path.
	const webOrigin = "https://github.com/"
	link, ok := strings.CutPrefix(row.SourceUrl, webOrigin)
	if !reviewRepo.MatchString(repo) || repoName == "." || repoName == ".." ||
		!ok || !strings.EqualFold(link, repo+"/pull/"+key) {
		return "", errReviewScope
	}

	const token = "token"
	targets := []fetchTarget{{origin: githubReviewOrigin, methods: []string{http.MethodGet}, credentials: []string{token}}}
	info := newCallInfo("github", in.secrets, targets)
	var credential string
	if in.secrets[token] != "" {
		credential = token
	}
	get := func(path, accept string) (string, error) {
		res, err := fetch(ctx, s.fetchClient, info, fetchRequest{
			Credential: credential, Method: http.MethodGet,
			URL:     githubReviewOrigin + "/repos/" + repo + path,
			Headers: map[string]string{"Accept": accept, "Cache-Control": "no-cache"},
		})
		if err != nil || res.Status != http.StatusOK {
			return "", errReviewDiff
		}
		return res.Body, nil
	}
	readBase := func() (string, error) {
		body, err := get("/pulls/"+key, "application/vnd.github+json")
		var pr reviewPull
		if err != nil || json.Unmarshal([]byte(body), &pr) != nil || pr.Number != number || pr.State != "open" ||
			!strings.EqualFold(pr.Base.Repo.FullName, repo) || !strings.EqualFold(pr.Head.SHA, row.Revision) ||
			!reviewSHA.MatchString(pr.Base.SHA) {
			return "", errReviewDiff
		}
		return strings.ToLower(pr.Base.SHA), nil
	}
	base, err := readBase()
	if err != nil {
		return "", err
	}
	// Pin both commits so a concurrent force push cannot substitute another revision.
	diff, err := get("/compare/"+base+"..."+strings.ToLower(row.Revision), "application/vnd.github.diff")
	if err != nil || len(diff) > maxReviewDiff || (diff != "" && !strings.HasPrefix(diff, "diff --git ")) {
		return "", errReviewDiff
	}
	if current, err := readBase(); err != nil || current != base {
		return "", errReviewDiff
	}
	current, err := s.q.GetSourceState(ctx, sourceID)
	if err != nil || current.Source.Generation != state.Source.Generation || current.PluginGeneration != state.PluginGeneration ||
		current.Digest != state.Digest || current.Source.BotID != botID {
		return "", errReviewScope
	}
	return diff, nil
}
