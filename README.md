# Luma

**Your cinema. Your taste.**

Luma is an early prototype for a self-hosted personal cinema. The goal is a single experience across Web, Android and Android TV, from discovering a film to playing it and shaping future recommendations.

## Try the storage prototype

With Go 1.24 or later, run `go test ./...` and `go vet ./...`. Use Node 22 or newer to run `node --test cmd/luma/recommend.test.cjs`. Tests use synthetic responses and require no cloud account. The prototypes below are for development only.

The first experiment connects a narrow playback interface to the [115 Go SDK](https://github.com/OpenListTeam/115-sdk-go). It preserves signed URLs and rejects mismatched or ambiguous responses. Live compatibility remains unverified.

## Roadmap

1. **Storage** — validate independent authorization, token rotation, paginated listing, URL expiry and range seeking against a dedicated test account. Keep write operations disabled during playback tests.
2. **Playback** — compare Media3 and libmpv on Android and TV using the same licensed samples. Measure startup time, seeking, audio sync, subtitles and hardware fallback.
3. **Library** — unify browsing and playback. Keep titles independent of file versions and use Jellyfin as the first playback backend.
4. **Discovery** — add optional metadata translation, personal recommendations and private feedback. Keep playback available without an AI provider.
5. **Packaging** — provide a guided setup and a single deployment entry point.

## Privacy and licensing

Never attach account credentials, signed URLs, personal catalogs or viewing history to public issues. Use synthetic fixtures. Luma is independent of the upstream projects. Project licensing is under review before distribution. Third-party dependencies retain their own licenses.

## Loopback media browser

Run `go run ./cmd/luma -local "/path/to/videos"` and open http://127.0.0.1:18096 on the same machine. Use a trusted single-user machine. Other local processes can access the selected videos. The index covers one directory level at startup. Playback depends on browser codec support. Search and source filters run locally. The server saves filenames, favorites, ratings, reason codes and resume positions in a single-user SQLite database. The default is Luma/library.sqlite under the OS user configuration directory. Override with `-db PATH` or use `-db :memory:` for disposable sessions. Prior browser-only progress is left untouched. Reload another browser to read changes. Concurrent updates to the same field use the last write received. The footer clears progress for currently indexed files and preserves feedback. Removed files retain their records in the database but disappear from API results. Keep the database private. Renaming a file or moving it to another directory changes its identity. Replacing a file in place retains its progress.

Optionally append `-openlist https://storage.example -dir /demo`. Set LUMA_OPENLIST_TOKEN in the process environment from a restricted read-only account. Never use an administrator token. The adapter uses POST /api/fs/list and streams via /p with the listing signature. Redirects are rejected. Restart to renew the index if links expire. Live server compatibility is pending.

## Android playback probe

Build with JDK 17, Gradle 8.13 and Android SDK 36 using `gradle -p android assembleDebug`. The phone and TV debug APK uses Media3 and the system document picker. A picker is required. No server connection is needed.

Select a local test clip. Record device model, codec, resolution, first-frame time, whether audio plays, seek behavior and any displayed error code. Test the same clip on each device. Keep filenames and private content out of reports. A successful build does not establish device compatibility.

For TVs without a document picker, generate a synthetic clip before building. Create the android/src/debug/assets directory first. The optional sample is bundled only with debug builds and stays out of Git.

```sh
ffmpeg -f lavfi -i testsrc2=size=1280x720:rate=24 -t 12 -an -c:v libx264 -crf 27 -g 24 -movflags frag_keyframe+empty_moov+default_base_moof android/src/debug/assets/Luma-720p.mp4
```

### Debug loopback stream

Start Luma with a dedicated folder containing only the test video. Verify the first indexed item before connecting a trusted device. Run `adb -s DEVICE reverse --no-rebind tcp:18096 tcp:18096` and select the cloud button. The debug app requests /media/0 over loopback. The label describes the intended test, but the actual source depends on the running server. The debug log tag LumaProbe reports first-frame time or a playback error code.

Other apps on the same device may access the forwarded port during this test. Remove the mapping with `adb -s DEVICE reverse --remove tcp:18096` and stop the server when finished.

### Android TV decoder matrix

Run `pwsh -File android/fixtures.ps1` with FFmpeg on PATH (libx264, libx265 and AAC required), then rebuild the debug APK. This regenerates four MP4 clips, one dual-audio MKV and SRT and ASS files in the debug assets folder. Keep the volume low. The first button runs the clips in sequence and seeks from roughly two seconds to five seconds.

The MKV uses English and Chinese track labels for two different test tones. At the seek, the player requests Chinese audio and checks the active Chinese ASS cue. The languages field shows decoder formats before the switch and at the end. The LumaProbe log reports first-frame and post-seek frame latency in milliseconds (-1 means unobserved), subtitle cue delivery, rendered audio buffers, video frames and dropped frames. Verify sound and visible captions separately. These short SDR fixtures do not test HDR output, sustained throughput or multichannel passthrough.

The matrix uses the experimental Media3 legacy text decoder for sidecar SRT. Default extraction lost the second cue when seeking into an active subtitle on a test TV. Recheck both paths when upgrading Media3. The fixture test records cue delivery, not pixel-level display.

### Optional LAN fixture

Only on a trusted private test network, run `go run ./cmd/fixture -bind HOST_IPV4 -device TV_IPV4` from the repository root. The process binds an ephemeral port for five minutes and serves only the generated 4K clip. It checks the source address and a random path. This is cleartext test traffic and unsuitable for personal media.

For a temporary debug build, save the printed URL in android/src/debug/assets/fixture-url.txt and allow only the test host alongside loopback in the debug network security XML. Keep both changes private. Build, install and select the LAN test before expiry. The SRT sidecar stays local. Stop the process, remove the URL file, restore the XML and rebuild before sharing an APK.

### Read-only library API

GET /api/v1/library returns an array of id, name, source and stream fields. Use the returned relative stream URL for GET or HEAD with optional byte ranges. IDs derive from source, folder and filename and survive directory reordering. The numeric /media/0 route is retained for earlier probes and can change between launches. This loopback development API has no authentication. Do not expose it to a network.

### Single-user state

GET /api/v1/state returns active IDs mapped to favorite, rating, reason, t (seconds), d (duration in seconds) and at (progress update time in Unix milliseconds). POST to the same endpoint with same-origin JSON. Actions are favorite, rating, progress and clear. Rating and reason are independent of the favorite flag. No feedback is sent to external models.

### Local artwork and metadata

Place movie.nfo beside movie.mp4, using the same basename. Luma reads title, plot, year, actor names and genres at startup. It looks for movie-poster.jpg, movie-poster.png, movie.jpg and movie.png in that order. The NFO limit is 1 MiB and the artwork limit is 8 MiB. Remote artwork references are ignored. OpenList entries currently use their filenames. Refresh metadata by restarting the server.

### Paired Android library preview

Start the server with -tv in addition to the media options. Use a trusted test computer and synthetic content. The Web UI stays on 127.0.0.1:18096. The optional device API binds only to 127.0.0.1:18097. Use adb -s DEVICE reverse --no-rebind tcp:18097 tcp:18097 on a trusted debug device. Open Luma (the library activity) and enter its six digits in the Web pairing dialog within two minutes. Five failed attempts invalidate the code. A new approval replaces the previous client.

This is a development-only ADB transport. No LAN access or public deployment is supported. Web access is unauthenticated on the host. Device credentials stay in process memory for up to 12 hours. Re-pair after restarting the activity or server. Disconnect in the Web UI to deny future requests. An already buffered stream may continue. Remove the mapping with adb -s DEVICE reverse --remove tcp:18097.

Refresh the TV library to pick up Web edits. Pause or return from playback to save progress. If Media3 cannot seek, playback starts from the beginning and an earlier exit preserves a later resume point. Indexed MP4 is preferable to unindexed fragmented MP4 for seeking.

### Metadata-only preview and recommendations

Run go run ./cmd/luma -nfo DIRECTORY with a flat folder of NFO files. Preview skips malformed entries, omits streams, disables device pairing and defaults to an in-memory database. Images are off by default. Use -art DIRECTORY to opt into local JPEG artwork named STEM-poster.jpg or STEM-backdrop.jpg for each matching STEM.nfo. Specify a separate -db file to keep preview feedback. This mode has its own item identities and does not merge with the video library.

The Web recommendation tab ranks unrated items using shared cast and genres. Favorites add two votes and likes or dislikes add or subtract one. Actor overlap has twice the base weight of genre overlap. Frequent features are discounted by the square root of the number of other matching titles. The shortlist shows up to 12 items after filtering. A reason limits the vote to that feature. Technical or storyline reasons do not affect cast and genre weights. This is a local heuristic with no external inference. Empty recommendations are expected before giving feedback.

## Web interface reference

Use Jellyfin Web v12.4 as the interaction and layout reference for future browsing changes. Keep Luma branding and one-step feedback. Review upstream behavior before changing these components.

- [Home library tiles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/homesections/sections/libraryTiles.ts) and [resume rows](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/homesections/sections/resume.ts) use landscape art. Keep 16:9 tiles and 2:3 posters for the main catalog.
- [Card styles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/cardbuilder/card.scss) guide spacing, secondary text and hover actions. Show quick feedback on focus and keep controls visible on touch devices.
- [Item details](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/apps/legacy/controllers/itemDetails/index.html) and [library styles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/styles/librarybrowser.scss) guide the backdrop, overlapping poster, information ribbon and action placement.

For visual review, check long titles, missing artwork, hover and keyboard actions, touch targets and shelf position after returning from details. Test narrow phones, tablets and desktop layouts. Use synthetic media for public screenshots and bug reports.
