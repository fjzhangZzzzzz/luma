# Luma

**Your cinema. Your taste.**

Luma is an early prototype for a self-hosted personal cinema. The goal is a single experience across Web, Android and Android TV, from discovering a film to playing it and shaping future recommendations.

## Try the storage prototype

With Go 1.24 or later, run `go test ./...` and `go vet ./...`. Tests use synthetic responses and require no cloud account. There is no runnable server or client release yet.

The first experiment connects a narrow playback interface to the [115 Go SDK](https://github.com/OpenListTeam/115-sdk-go). It preserves signed URLs and rejects mismatched or ambiguous responses. Live compatibility remains unverified.

## Roadmap

1. **Storage** — validate independent authorization, token rotation, paginated listing, URL expiry and range seeking against a dedicated test account. Keep write operations disabled during playback tests.
2. **Playback** — compare Media3 and libmpv on Android and TV using the same licensed samples. Measure startup time, seeking, audio sync, subtitles and hardware fallback.
3. **Library** — unify browsing and playback. Keep titles independent of file versions and use Jellyfin as the first playback backend.
4. **Discovery** — add optional metadata translation, personal recommendations and private feedback. Keep playback available without an AI provider.
5. **Packaging** — provide a guided setup and a single deployment entry point.

## Privacy and licensing

Never attach account credentials, signed URLs, personal catalogs or viewing history to public issues. Use synthetic fixtures. Luma is independent of the upstream projects. Project licensing is under review before distribution. Third-party dependencies retain their own licenses.
