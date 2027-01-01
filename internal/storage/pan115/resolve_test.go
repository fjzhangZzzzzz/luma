package pan115

import (
	"context"
	"encoding/json"
	"errors"
	sdk "github.com/OpenListTeam/115-sdk-go"
	"testing"
)

type fake string

func (f fake) DownURL(_ context.Context, code, ua string) (sdk.DownURLResp, error) {
	if code != "demo" || ua != "LumaTest" {
		return nil, errors.New("unexpected request")
	}
	var r sdk.DownURLResp
	err := json.Unmarshal([]byte(f), &r)
	return r, err
}
func TestResolve(t *testing.T) {
	const signed = "https://media.example/video?sig=a%2Bb"
	const good = fake(`{"1":{"pick_code":"demo","url":{"url":"https://media.example/video?sig=a%2Bb"}}}`)
	got, err := Resolve(t.Context(), good, "demo", "LumaTest")
	if err != nil || got != signed {
		t.Fatal("signed URL changed")
	}
	for _, src := range []fake{`{}`, `invalid`, `{"1":{},"2":{}}`, `{"1":{"pick_code":"other","url":{"url":"https://media.example/"}}}`, `{"1":{"pick_code":"demo","url":{"url":"http://media.example/"}}}`} {
		if got, err := Resolve(t.Context(), src, "demo", "LumaTest"); got != "" || err != ErrUnavailable {
			t.Fatal("unsafe response accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Resolve(ctx, good, "demo", "LumaTest"); err != context.Canceled {
		t.Fatal("cancellation lost")
	}
}
