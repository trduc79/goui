package shellx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The ADF fast path. `az` starts a Python interpreter for every call (1-3 s); the
// Azure Resource Manager REST API answers the same questions in a few hundred
// milliseconds. The helper asks az for a management token once (az stays the one
// place that holds the login), keeps it in memory until 5 minutes before it
// expires, and calls a short fixed list of Data Factory endpoints itself:
//
//	GET  .../factories[/name]/{pipelines|triggers|linkedservices|datasets|integrationRuntimes}[/name]
//	GET  .../factories/{name}/pipelineruns/{id}
//	POST .../factories/{name}/{queryPipelineRuns|queryTriggerRuns|pipelineruns/{id}/queryActivityruns}
//
// and, only with -shell-adf-write (adfwrite.go), two writes:
//
//	POST .../factories/{name}/pipelines/{name}/createRun   (a rerun)
//	POST .../factories/{name}/pipelineruns/{id}/cancel
//
// Everything else is a read (the POSTs are queries), the path
// is built here from validated names, and a nextLink is followed only on the same
// host. The token is never logged, written or sent over the link. Any problem
// (no token, a refusal, a network error) falls back to the az command, so the
// recipes behave the same without the fast path. Turn it off with
// -shell-adf-rest=false.

const (
	armDefaultBase = "https://management.azure.com"
	armAPIVersion  = "2018-06-01"
	maxARMPages    = 10
)

type armReq struct {
	Method string
	Path   string // with {sub} where the subscription id goes
	Body   any    // POST: marshalled as JSON
	Query  string // extra query parameters built by the caller from fixed words, "a=b&c=d"
}

type armToken struct {
	tok string
	exp time.Time
}

// tokenState holds the access tokens the helper fetched from az, by resource.
type tokenState struct {
	tokMu sync.Mutex
	toks  map[string]armToken
	subs  map[string]string // subscription name or "" -> id
}

var guidOnlyRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// azToken returns an access token for a resource from az's login. It stays in the
// helper's memory until 5 minutes before it expires.
func (s *Service) azToken(ctx context.Context, resource string) (string, error) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	if t, ok := s.toks[resource]; ok && s.clock().Before(t.exp.Add(-5*time.Minute)) {
		return t.tok, nil
	}
	res, err := s.runAz(ctx, []string{"account", "get-access-token", "--resource", resource, "-o", "json", "--only-show-errors"})
	if err != nil || res.Exit != 0 {
		return "", errors.New("could not get an access token from az (is az logged in on the remote?)")
	}
	v, err := decodeOrdered(res.Stdout)
	o, ok := v.(*obj)
	if err != nil || !ok {
		return "", errors.New("az printed no token")
	}
	tok := str(o.vals["accessToken"])
	if tok == "" {
		return "", errors.New("az printed no token")
	}
	exp := s.clock().Add(20 * time.Minute)
	if n, ok := o.vals["expires_on"].(json.Number); ok {
		if sec, err := n.Int64(); err == nil {
			exp = time.Unix(sec, 0)
		}
	}
	if s.toks == nil {
		s.toks = map[string]armToken{}
	}
	s.toks[resource] = armToken{tok, exp}
	return tok, nil
}

// armSubscription is the subscription id to use: the context value sub (an id or a
// name), else az's default.
func (s *Service) armSubscription(ctx context.Context) (string, error) {
	want, _ := s.ctx.Get("sub")
	if guidOnlyRe.MatchString(want) {
		return want, nil
	}
	s.tokMu.Lock()
	if id, ok := s.subs[want]; ok {
		s.tokMu.Unlock()
		return id, nil
	}
	s.tokMu.Unlock()
	args := []string{"account", "show", "-o", "json", "--only-show-errors"}
	if want != "" {
		args = append(args, "--subscription", want)
	}
	res, err := s.runAz(ctx, args)
	if err != nil || res.Exit != 0 {
		return "", errors.New("could not read the Azure subscription from az")
	}
	v, err := decodeOrdered(res.Stdout)
	o, ok := v.(*obj)
	if err != nil || !ok || !guidOnlyRe.MatchString(str(o.vals["id"])) {
		return "", errors.New("az printed no subscription id")
	}
	id := str(o.vals["id"])
	s.tokMu.Lock()
	if s.subs == nil {
		s.subs = map[string]string{}
	}
	s.subs[want] = id
	s.tokMu.Unlock()
	return id, nil
}

func (s *Service) armBaseURL() string {
	if s.armBase != "" {
		return s.armBase
	}
	return armDefaultBase
}

// arm sends one request and returns the JSON, following nextLink on the same host
// and merging the pages of a list into one {"value":[...]}.
func (s *Service) arm(ctx context.Context, r armReq) ([]byte, error) {
	if s.cfg.NoRest {
		return nil, errors.New("rest is off")
	}
	sub, err := s.armSubscription(ctx)
	if err != nil {
		return nil, err
	}
	tok, err := s.azToken(ctx, armDefaultBase+"/")
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(s.armBaseURL())
	if err != nil {
		return nil, err
	}
	u := base.String() + strings.ReplaceAll(r.Path, "{sub}", sub) + "?api-version=" + armAPIVersion
	if r.Query != "" {
		u += "&" + r.Query
	}
	var merged []any
	for page := 0; page < maxARMPages; page++ {
		body, err := s.armOnce(ctx, r.Method, u, tok, r.Body)
		if err != nil {
			return nil, err
		}
		if r.Method != http.MethodGet {
			return body, nil
		}
		v, err := decodeOrdered(body)
		o, ok := v.(*obj)
		if err != nil || !ok {
			return body, nil // a single resource, or not JSON: as it is
		}
		arr, isList := o.vals["value"].([]any)
		if !isList {
			return body, nil
		}
		merged = append(merged, arr...)
		next := str(o.vals["nextLink"])
		if next == "" {
			return mergedList(merged), nil
		}
		nu, err := url.Parse(next)
		if err != nil || nu.Host != base.Host || nu.Scheme != base.Scheme {
			return mergedList(merged), nil // never send the token elsewhere
		}
		u = next
	}
	return mergedList(merged), nil
}

// mergedList prints the rows of all pages as one {"value":[...]} document.
func mergedList(rows []any) []byte {
	if rows == nil {
		rows = []any{}
	}
	return []byte(`{"value":` + compactJSON(rows) + `}`)
}

var armClient = &http.Client{Timeout: 90 * time.Second}

func (s *Service) armOnce(ctx context.Context, method, u, tok string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := marshalNoEscape(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "goui-helper")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := armClient.Do(req)
	if err != nil {
		return nil, errors.New("the Azure management endpoint is not reachable")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(s.cfg.CaptureMax)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > s.cfg.CaptureMax {
		return nil, fmt.Errorf("the answer is larger than %d MB", s.cfg.CaptureMax>>20)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("the Azure management endpoint answered %d", resp.StatusCode)
	}
	return b, nil
}
