package monloader

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/monbooru/monbooru/internal/shared/contract"
)

var ErrBlacklistUnsupported = errors.New("MonLoader version does not support blacklist management")

type BlacklistStatusError int

func (e BlacklistStatusError) Error() string { return http.StatusText(int(e)) }

const blacklistPath = "/api/v1/blacklist"

func (l *Link) BlacklistOptions(ctx context.Context, tag string) (contract.BlacklistOptions, error) {
	var result contract.BlacklistOptions
	path := blacklistPath + "?" + url.Values{"tag": {tag}}.Encode()
	resp, err := l.client.Do(ctx, http.MethodGet, path, nil)
	err = readBlacklistResponse(resp, err, &result)
	return result, err
}

func (l *Link) AddBlacklistTag(ctx context.Context, req contract.BlacklistAddRequest) (contract.BlacklistAddResult, error) {
	var result contract.BlacklistAddResult
	resp, err := l.client.Post(ctx, blacklistPath, req)
	err = readBlacklistResponse(resp, err, &result)
	return result, err
}

func readBlacklistResponse(resp *http.Response, err error, result any) error {
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(resp.Body).Decode(result)
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return ErrBlacklistUnsupported
	default:
		return BlacklistStatusError(resp.StatusCode)
	}
}
