package pan115

import (
	"context"
	"errors"
	sdk "github.com/OpenListTeam/115-sdk-go"
	"net/url"
	"strings"
)

type Source interface {
	DownURL(context.Context, string, string) (sdk.DownURLResp, error)
}

var _ Source = (*sdk.Client)(nil)

var ErrUnavailable = errors.New("playback URL unavailable")

// Resolve returns a short-lived URL for the requesting player. Never log it.
func Resolve(ctx context.Context, src Source, code, agent string) (string, error) {
	if strings.TrimSpace(code) == "" || strings.TrimSpace(agent) == "" || strings.ContainsAny(agent, "\r\n") {
		return "", ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rows, err := src.DownURL(ctx, code, agent)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", ErrUnavailable
	}
	if len(rows) != 1 {
		return "", ErrUnavailable
	}
	for _, row := range rows {
		raw := row.URL.URL
		u, err := url.Parse(raw)
		if row.PickCode != code || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return "", ErrUnavailable
		}
		return raw, nil
	}
	return "", ErrUnavailable
}
