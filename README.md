# Luma

**Your cinema. Your taste.**

Luma is a pilot release for a self-hosted personal cinema. The goal is a single experience across Web, Android and Android TV, from discovering a film to playing it and shaping future recommendations.

## Start with a local library

Run `luma setup PATH` with a new configuration filename in a private directory.
Select a media directory, database and loopback port when prompted. Restart with
`luma -config PATH`. Keep the directory private, especially on Windows where
files inherit access permissions. See [backup and recovery](docs/release.md)
before upgrading. Database backups are unencrypted and exclude media files.

Web compatibility playback uses MediaSource when supported and otherwise
uses the browser's native player. It retains a rolling buffer during long
transcodes. Enter an absolute position (minutes:seconds or hours:minutes:seconds)
to jump outside that window on a seekable source. The player starts another
transcode at the requested time and saves progress on the original timeline.

The local Web player can inspect audio tracks on demand when FFmpeg is enabled. Pick a numbered track to restart compatibility playback at the current time. The selector shows the codec and channel layout where available. Returning to native playback restores browser track selection. Speed stays in effect for the current page.

Android and TV can attach a local UTF-8 SRT or WebVTT file up to 2 MiB from the player subtitle menu when the device has a document picker. Subtitle data stays in memory for this playback only. Switching on a seekable stream retains position. A non-seekable stream already in progress keeps its existing subtitles.

Under the player, open the subtitle controls to select a UTF-8 SRT or WebVTT
file up to 2 MiB. The browser reads the file locally and discards the cues
when you leave the title. Positive delay shows subtitles later. Formatting and
positioning are ignored. This does not extract embedded subtitle tracks.

## Try the storage prototype

With Go 1.24 or later, run `go test ./...` and `go vet ./...`. Use Node 22 or newer to run `node --test cmd/luma/recommend.test.cjs`. Tests use synthetic responses and require no cloud account. The prototypes below are for development only.

The first experiment connects a narrow playback interface to the [115 Go SDK](https://github.com/OpenListTeam/115-sdk-go). It preserves signed URLs and rejects mismatched or ambiguous responses. Live compatibility remains unverified.

## Roadmap

See the [functional roadmap](ROADMAP.md) for current limits, implementation order and acceptance criteria. The clients can switch between versions of a movie. See [version matching](#version-matching) for the matching rules and their limits.

## Privacy and licensing

Never attach account credentials, signed URLs, personal catalogs or viewing history to public issues. Use synthetic fixtures. Luma is independent of the upstream projects. Luma’s original code is licensed under [Apache-2.0](LICENSE). Third-party dependencies retain their own licenses.

## Separate private library

On a trusted single-user computer, start a second instance with its own absolute paths and a distinct loopback port. Create a dedicated directory named `.luma-private` outside shared trees and keep it and its parent accessible only to your account. Use a new database. Supply a trusted TLS certificate valid for 127.0.0.1 and set a distinct random `LUMA_PRIVATE_PASSWORD` in the process environment (at least 32 printable non-space ASCII characters with 12 distinct characters). Do not reuse the family password.

    luma -private-library -local /absolute/personal/.luma-private -db /absolute/personal/private.sqlite -web-port 18198 -local-rescan -tls-cert /absolute/personal/cert.pem -tls-key /absolute/personal/key.pem

Open https://127.0.0.1:18198 and sign in. Sessions expire after 12 hours or on restart. The private page hides its contents in background tabs and checks the session before revealing them again. It also checks once a minute while visible. A failed check returns you to login. Checks do not extend the session. Signing out revokes the current session, cancels active transfers and notifies other tabs in the same browser. Already buffered or saved data cannot be recalled. Local review, search, playback, favorites and feedback use this instance. For confirmed copies use a separate staging directory and the normal staging import flags. Use separate feeds, covers and backups. Keep remote providers disabled unless you intend to share data with them.

The private home page shows up to 20 pending recommendations, even before
the first video is imported. Select a card to focus that candidate in
review. Home cards only use local candidate covers. Opening the review
dialog can use a configured remote cover provider. An empty queue offers
a direct link to paste a list or add a code.

Private mode optionally reads one OpenList folder with `-private-openlist ORIGIN -dir /personal` and a dedicated read-only `LUMA_PRIVATE_OPENLIST_TOKEN`. Use HTTPS or a local tunnel on 127.0.0.1. Use a separate origin or directory from staging. Subdirectories are skipped by default. Add `-openlist-recursive` to include non-hidden descendants of this folder. A failed child listing invalidates the entire refresh. In a private library, follow or unfollow an actor on the title detail page. The home screen groups matching candidates with playable entries first. This updates the same versioned preferences used for review. For existing private OpenList files, point `-catalog` at a directory inside `.luma-private` containing `catalog.json`. Each array entry uses the exact library file ID and optional title, year, actors, genres, plot and ratings in the feed format. The same optional ID-based artwork layout as STRM is supported. This local overlay never queues a download or creates a candidate. Nonempty fields from a matched candidate take priority. Refresh the library after replacing the snapshot.

A rated private title shows how many other pending candidates gain or lose local ranking points compared with removing that rating and leaving favorites intact. Up to three examples open directly in review. Technical complaints do not train content preferences. The comparison is computed locally without saving a second profile.

Private library cards and details show source ratings. The library can sort JAVLibrary and JAVBus separately, with missing scores last. For a unique code, a legacy filename prefix such as `[8.1 9.25] TEST-123` supplies JAVLibrary then JAVBus scores. A single score represents JAVLibrary. Catalog ratings take precedence per source. Filename values never supply vote counts or create acquisition evidence. A single unambiguous code in a unique cloud filename can link a pending candidate to playback, cast, genres and synopsis. The private planner also blocks repeat downloads for an embedded unambiguous code. Rated matches leave the private home candidate shelves but remain available in the library. A match does not mark a delivery or change a decision. Use `-local-rescan` to refresh signed links manually, or `-private-rescan 15m` for both periodic and manual refresh (minimum five minutes). An empty cloud response or failed scan preserves the last index. Reload the page to see changes. Startup translation is disabled for this source.

Private mode rejects device pairing, non-loopback listeners, container mode and shared library databases. The private database marker survives backup and restore. Ordinary scans skip the hidden folder and refuse explicit roots inside it. Never mount the private tree inside another media service. Do not open the private database or folder with older builds that lack these checks. Keep the host and browser trusted. Login does not encrypt media or the database at rest. Local processes running as your user can read your files. Stop the process when finished.

## Loopback media browser

Run `go run ./cmd/luma -local "/path/to/videos"` and open http://127.0.0.1:18096 on the same machine. Use a trusted single-user machine. Other local processes can access the selected videos. By default the index covers one directory level at startup. Pass `-recursive` with `-local` to include subdirectories except dot-prefixed directories. Only select a root whose entire subtree can be shared with this profile. Use `-openlist-recursive` with `-openlist` and a dedicated `-dir` to scan nested folders at startup. A failed subtree aborts startup. See the [isolated container trial](docs/container.md) for local videos. Playback depends on browser codec support. Search and source filters run locally. The server saves filenames, favorites, ratings, reason codes and resume positions in a single-user SQLite database. The default is Luma/library.sqlite under the OS user configuration directory. Override with `-db PATH` or use `-db :memory:` for disposable sessions. Prior browser-only progress is left untouched. Reload another browser to read changes. Concurrent updates to the same field use the last write received. The footer clears progress for currently indexed files and preserves feedback. Removed files retain their records in the database but disappear from API results. Keep the database private. Renaming a file or moving it to another directory changes its identity. Replacing a file in place retains its progress.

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

Web, Android and TV offer Next Episode for consecutive, uniquely identified episodes within one season. Selecting it checks the next episode’s own resume position. Missing episodes, specials and ambiguous versions require manual selection.

Android and TV keep refresh and device actions above the scrolling list.
Disconnecting asks for confirmation. Search matches all whitespace-separated
terms across title, series, actor, genre and year in the current category.
If there are no matches, expand the same query to the full library.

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

### Read-only pilot

Use `-strm-root ROOT -strm-origin ORIGIN -strm-prefix /d/library/` to scan ROOT/Movies and ROOT/TV. Both folders must exist. Each pointer must match the origin and the corresponding Movies/ or TV/ subtree under the prefix. The proxy uses the same origin's /p/ route. It never follows redirects. Restart to rescan or set `-strm-rescan 30m` on a dedicated STRM library. An unreadable or empty Movies or TV subtree keeps the last snapshot during periodic refresh. Optionally supply `-catalog DIRECTORY` for a private catalog.json array keyed by library id with title, year, plot, genres and actors. Artwork filenames are ID-poster.jpg and ID-backdrop.jpg. Keep paths stable to retain feedback.

Use `-web-port 18196` for an alternate local port and `-ffmpeg /usr/bin/ffmpeg` to enable one on-demand browser compatibility stream. This mode outputs up to 1280×720, can restart at a saved position and omits subtitles. Compatibility playback stores absolute progress even when the full duration is unknown (duration 0). Seeking to a previous checkpoint depends on a seekable source. Direct playback supports seeking when the source permits it. Web and Android check the latest server position before resuming and refresh Continue Watching when the library returns to the foreground. A failed check asks you to retry. No background polling is required.

In loopback review, pending summaries show actors, genres and per-source scores with vote counts. Search by actor or genre as well as code or title. Rating filters narrow the list to pending entries. Score and vote thresholds must both pass at one source. Unknown counts cannot pass a vote threshold. Filters do not modify decisions or the 720p qualification rules.

For private cover previews, point `-candidate-covers` at a dedicated directory outside the library, catalog, artwork and staging trees. Supply trusted local JPEGs named by canonical code, such as `TEST-1.jpg`. Use up to 4 MiB, 4096 pixels per side and six megapixels per file. The loopback review list loads images on demand and lets you expand them. Missing or invalid images are omitted. The server re-encodes pixels without image metadata. Review covers are separate from shared library artwork and are never fetched from feed URLs.

Optional `-candidate-cover-url https://images.example.org/covers` requests `/covers/TEST-1.jpg` from a trusted source when a pending row needs a cover. **This discloses candidate codes to that source**, including codes from manual entries. Leave it unset for local-only review. Only HTTPS or numeric loopback HTTP is accepted. No redirects, cookies or account headers are forwarded. Existing local files take precedence even if unreadable. Successful JPEG responses are reused for 30 minutes and failures for one minute in a process-local cache bounded by 128 entries and 16 MiB of encoded images. No cover is written to disk.

Open the candidate review dialog from the footer or pass `-feeds DIRECTORY` to ingest local JSON arrays on startup. Example entry `{"code":"DEMO-123","title":"Example","height":1080,"classic":false,"qualified":false,"story":false,"subtitles":true}`. Reimporting a code preserves its original decision. Each file is atomic. Approval records intent only. Archiving removes matching movies from suggestions after refresh, including local fallback ranking. The match uses the complete normalized filename stem and any versions sharing its work ID. Undo restores eligibility. Files remain searchable and playable. Dispatch is disabled by default. An optional `-dispatch-url` with LUMA_DISPATCH_KEY enables a separate explicit confirmation for a matching approved plan. The receiver gets only sourceId and target. The receiver may act immediately. Dispatch requires a persistent SQLite database. Once reserved, a candidate cannot be undone, including after a restart with dispatch disabled. An unknown outcome blocks replay. If the receiver independently confirms acceptance, wait at least 30 seconds after sending and enter its exact Idempotency-Key in the local review dialog with dispatch enabled. This records a manual confirmation against the original approved source and target without contacting the receiver or retrying. Leave uncertain outcomes unresolved. For accepted requests the review dialog offers a preview when exactly one playable filename matches the target. Verify its content before rating it. A matching filename does not prove delivery. Check the receiver before taking further action. Keep candidate data and personal metadata out of the source tree.

See [packaging and recovery](docs/release.md) for server archives and the offline recovery exercise.

### Optional services

- From a server ZIP, run `luma jellyfin-exporter` in a private writable directory. This creates `jellyfin_catalog.py` without replacing an existing file. Use Python 3 with SQLite to run it separately. The server does not execute Python. From a source checkout the same script lives in `scripts/`.
- Use `python jellyfin_catalog.py DATABASE NEW_DIRECTORY --metadata METADATA_DIRECTORY` to export an ordinary Movies and TV catalog. The read-only transaction requires the supported Jellyfin schema and readable SQLite WAL. Pass `--previous PREVIOUS_DIRECTORY` to reuse identical local images. The optional `--movie-ids` flag reads IMDb and TMDB values from `BaseItemProviders` for matched movies only. It exports stable hashes for version grouping. Keep these private because they can be matched to known movies. Upgrade the server before enabling this flag. Older servers reject the new catalog fields. Malformed or conflicting identifiers abort export without publishing a partial directory. Treat exports as private. For the default Linux mount use `/media`. For another location run the exporter on the server OS with `--strm-root` set to the same absolute path as Luma’s `-strm-root`. This changes only the file identity calculation. The Jellyfin source paths remain restricted to `/media/Movies` and `/media/TV`.
- With a dedicated `-local DIRECTORY` library, enable `-local-rescan` to rescan from the loopback candidate review page after delivery. Publish completed files atomically into that directory. A scan reads the original folder using the existing recursion setting and keeps the previous index on failure or an empty scan. Newly indexed titles become visible to family devices. The scan button is unavailable over HTTPS and the device API. The option excludes mixed sources, container HTTP and offline indexing.
- Provide `-versions DIRECTORY` to load local JSON arrays such as `[{"code":"DEMO-123","sourceId":"source_1","ext":"mkv","height":1080,"subtitles":true}]`. The Web review dialog shows a proposed filename or a blocker for each approval. Source IDs are opaque references. This preview does not check storage or execute the plan.
- Alternatively set `-versions-url URL` for a trusted HTTPS endpoint serving the same complete JSON array. Choose one inventory source. Each refresh withdraws the old inventory before fetching, then publishes only a fully validated snapshot. Empty, failed or malformed responses leave no usable sources. Reviews and prior dispatch receipts remain intact. The Web confirmation is bound to the displayed snapshot, even if the source ID and filename are unchanged. Reopen review after a refresh. Never reuse a source ID for different content at the receiver.
- Use `-listing-dir DIRECTORY -discover-every 15m` to import saved public charts on startup, on refresh and periodically. Place completed UTF-8 .html or .htm files directly in this trusted directory. Each page is independent. An unreadable or invalid page reports an incomplete refresh while valid files still load. Repeated imports can fill blank or code-only pending titles. Existing descriptive titles and reviewed decisions are preserved.
- For a trusted public HTML chart, set `-discover-listing https://example.org/chart`.
  This opt-in source uses the same startup, manual and scheduled checks as
  other subscriptions. The local review page also accepts a saved UTF-8 HTML
  file (4 MiB maximum). Preview and confirm before adding new codes. The
  saved file is parsed on the local server and not retained. Choose only
  public pages without account data. No linked resources or scripts are run.
  Supported cards use `div.video` with a `div.id` code, optional `div.title`
  and optional ten-point `div.score` such as `(8.4)`. The first valid card per
  code wins. Up to 500 cards are parsed. No pagination, votes, quality,
  images or download URLs are inferred. Scores are labeled `Listing` and
  do not qualify 720p automatically. Use matching local NFOs and covers for
  additional evidence. A separately enabled remote cover provider receives
  candidate codes when viewed. Access gates and redirects stop discovery.
- Use `-candidate-nfo DIRECTORY` to enrich pending candidates from trusted local movie NFOs. Keep this directory outside the library and staging trees. Use canonical names like `TEST-123.nfo`. Startup, scheduled discovery and manual refresh look for matching files only. After pasting a list, refresh to pick up local metadata. Missing actor lists, genres and plot can be filled independently. Named ratings such as `<ratings><rating name="Panel" max="5"><value>4.5</value><votes>42</votes></rating></ratings>` are normalized to 0–10. Up to eight distinct sources are retained. Existing source scores, reviewed items and files stay unchanged. Unattributed top-level ratings are ignored. Only newly stored scores can trigger a configured rating rule. A malformed matching file cancels the NFO batch. Limits are 1 MiB per file and 32 MiB per refresh.
- In local review, paste up to 200 nonempty plain-text lines using the same code and height notation as RSS. Preview first. Each eligible line becomes a candidate title. Remove private notes before confirming. Duplicate codes (including previously reviewed items), paths, links and ambiguous lines are skipped. Confirmation checks the preview again in one transaction. It only adds pending candidates. It never fetches a pasted URL or submits a download. If a remote cover provider is configured, viewing new candidates may request covers by code as described above.
- Add `-discover-xml https://example.org/catalog.xml` for one trusted RSS 2.0 or Atom subscription alongside JSON. Use UTF-8 with an RSS, Atom or XML content type. Each title must contain exactly one code such as `TEST-123` (2–16 alphanumeric prefix characters starting with a letter, hyphen, 2–9 digits). A single 720p, 1080p, 1440p, 2160p or 4320p label supplies a quality hint. Plain descriptions or summaries and categories supply plot and genre hints. Links, enclosures and markup are ignored. A nonempty feed with no usable entries reports a refresh failure. Existing decisions stay intact. The same schedule and local refresh button cover both feeds.
- Configure `-discover-url URL` for an explicit HTTPS JSON feed using the candidate format above. Use `-discover-every 6h` for both configured subscriptions (minimum 15 minutes, otherwise fetch once on startup). No URL credentials or redirects. The adapter only imports metadata and never approves candidates.
- Translation is off by default. A compatible local chat completions server can be selected with `-translate-url http://127.0.0.1:8080/v1 -translate-model MODEL -translate-limit 5`. A zero limit reuses cached results. Supply credentials through LUMA_TRANSLATE_KEY if required. Remote HTTPS requests also require `-allow-remote-translation`. The selected provider receives plot text. Originals remain visible in details.
- A separate authenticated web endpoint requires `-https-addr ADDRESS:PORT -https-host HOST -tls-cert CERT -tls-key KEY` and LUMA_WEB_PASSWORD set to a random high-entropy password (at least 32 printable ASCII characters with 12 distinct characters). HOST must match the browser authority including any nonstandard port. Protect the local listener and keep it on loopback. The HTTPS browser shares family library access, recommendations and playback state. Candidate review, plans, dispatch and device administration are unavailable through this listener. Restarting invalidates browser sessions. HTTPS is disabled by default.

### Paired Android library preview

Android protects setup and pairing screens from screenshots and disables recent-task snapshots on Android 13 and newer. Ordinary playback still supports screenshots. Pairing persists in app-private, backup-excluded storage. Sign out on shared devices. These controls do not unlock the separate private Web library.

Start the server with -tv in addition to the media options. Use a trusted test computer and synthetic content. The Web UI stays on 127.0.0.1:18096. The optional device API binds only to 127.0.0.1:18097. Use adb -s DEVICE reverse --no-rebind tcp:18097 tcp:18097 on a trusted debug device. Open Luma (the library activity) and enter its six digits in the Web pairing dialog within two minutes. Five failed attempts invalidate the code. Up to eight devices can be linked. Revoke a single session or all devices from the pairing dialog.

Before changing a device certificate, validate staged files offline with
the same IP, allowlist, key and leaf checks used at startup. For example:

    luma check-device-tls -device-https 10.0.0.2:18497 -device-allow 10.0.0.3 -device-cert new.pem -device-key new.key -min-days 30

The command prints the leaf SHA-256 fingerprint and Unix expiry time on
success. It opens no ports and does not modify any files or pairings. It
cannot verify connectivity or Android trust. Compare the fingerprint
through a trusted channel before pairing again. The local admin home page
warns during the final 14 days. Replace the certificate before expiry,
since an expired device identity prevents a configured server from starting.

For a trusted home LAN during development, use `-tv -device-http 10.0.0.2:18497 -device-allow 10.0.0.3`. This requires a private IPv4 address and explicit device allowlist. Pairing is still required. HTTP exposes media and device credentials to anyone able to intercept traffic. Do not forward the port. To switch from HTTPS, explicitly reconnect using the new profile in Android. Existing HTTPS sessions never downgrade automatically.

ADB is a debug transport. For an encrypted private network connection, add `-device-https PRIVATE_IP:PORT -device-allow PHONE_IP,TV_IP -device-cert CERT -device-key KEY` to `-tv`. Supply an unexpired certificate with an IP subject alternative name matching the server. Reserve client addresses. Changes to the allowed hosts require a restart. Alternatively use a trusted HTTPS reverse proxy that forwards the device API only, setting Host to 127.0.0.1:18097 and preserving Authorization and Range. Keep the unauthenticated web listener private on loopback. Each approved client remains linked for up to 30 days. The server stores a token digest. HTTPS clients save the credential in app-private storage excluded from backups. Debug devices also retain their exact loopback pairing. Recreate the ADB mapping after reconnecting. Disconnect in the Web UI to deny future requests. An already buffered stream may continue. Remove the mapping with adb -s DEVICE reverse --remove tcp:18097.

Refresh the TV library to pick up Web edits. Android saves progress every 20 seconds during active foreground playback and on pause or exit. A connection failure can prevent a save. If Media3 cannot seek, playback starts from the beginning and an earlier exit preserves a later resume point. Indexed MP4 is preferable to unindexed fragmented MP4 for seeking.

### Metadata-only preview and recommendations

Run go run ./cmd/luma -nfo DIRECTORY with a flat folder of NFO files. Preview skips malformed entries, omits streams, disables device pairing and defaults to an in-memory database. Images are off by default. Use -art DIRECTORY to opt into local JPEG artwork named STEM-poster.jpg or STEM-backdrop.jpg for each matching STEM.nfo. Specify a separate -db file to keep preview feedback. This mode has its own item identities and does not merge with the video library.

The Web recommendation tab ranks unrated items using shared cast and genres. Favorites add two votes and likes or dislikes add or subtract one. Actor overlap has twice the base weight of genre overlap. Frequent features are discounted by the square root of the number of other matching titles. The shortlist shows up to 12 items after filtering. A reason limits the vote to that feature. Technical or storyline reasons do not affect cast and genre weights. This is a local heuristic with no external inference. Empty recommendations are expected before giving feedback.

## Web interface reference

Use Jellyfin Web v12.4 as the interaction and layout reference for future browsing changes. Keep Luma branding and one-step feedback. Review upstream behavior before changing these components.

- [Home library tiles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/homesections/sections/libraryTiles.ts) and [resume rows](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/homesections/sections/resume.ts) use landscape art. Keep 16:9 tiles and 2:3 posters for the main catalog.
- [Card styles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/components/cardbuilder/card.scss) guide spacing, secondary text and hover actions. Show quick feedback on focus and keep controls visible on touch devices.
- [Item details](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/apps/legacy/controllers/itemDetails/index.html) and [library styles](https://github.com/jellyfin/jellyfin-web/blob/v12.4/src/styles/librarybrowser.scss) guide the backdrop, overlapping poster, information ribbon and action placement.

For visual review, check long titles, missing artwork, hover and keyboard actions, touch targets and shelf position after returning from details. Test narrow phones, tablets and desktop layouts. Use synthetic media for public screenshots and bug reports.

## Recommendations and optional candidate advice

Web and paired Android clients request `GET /api/v1/recommendations`. Ranking runs locally and uses explicit feedback. The clients can fall back to local scoring with older servers.

For optional review on the loopback Web UI, set `-advisor-url` to a local chat completions endpoint and specify `-advisor-model`. Supply a key through `LUMA_ADVISOR_KEY` only when required. HTTPS endpoints require explicit `-allow-remote-advisor`. Leave these options unset for offline use.

Enable `-home-advisor` only if you want the private home page to automatically send up to 12 eligible local recommendations to the configured advisor on load and when the selection changes. The default preference favors story and character relationships, then picture quality. The featured row subtracts three points per position in the local ranking from the model score. Cards show the original model score and explanation. The local shelf stays available independently.

Featured cards reuse cached Chinese synopses. Set `-home-translations 3` to automatically send missing synopses for the first three featured cards to the translation provider. The default is zero. The hourly candidate quota covers both automatic and manual requests.

With `-advisor-excerpts`, a title that is empty after filtering can be replaced with up to 100 characters of the synopsis. Luma removes exact cast-name matches and the catalog code, but excerpts may still identify people or works. This option defaults to off.

Each ranking request can disclose up to 12 pending titles, their resolution, positional indexes and your preference text to the configured provider. Web review selects the first 12 eligible pending rows matching the current filters. It excludes skipped and blocked items. A stale selection fails without substituting other titles. The provider receives neither internal IDs nor local display order. Requests without an explicit selection retain the legacy latest-first limit and exclude skipped candidates. With a version inventory, Luma uses the selected resolution. Titles may identify your interests. The server caches results in SQLite and limits new requests to six per hour. The advisor caps completions at 1,200 tokens and uses `max_completion_tokens` for GPT-5 and later numbered GPT models and numbered o-series models. It does not retry rejected requests automatically. Advice cannot approve, download or rename media. Review the queue manually before dispatch.

### After preview

Once a preview decision is saved, local review offers a separate content
vote. Like or dislike the cast, theme, story, or cast and theme together.
Only matching candidate metadata contributes to local shortlist scores.
Missing evidence has no effect. Changing a file decision never casts a vote.
One versioned vote per candidate can be changed or cleared. A stale edit
requires a refresh. A linked library rating or favorite takes precedence.
This signal is confined to local candidate ranking and is not sent to the
advisor, shared library or paired devices.

### Match sources before approval

The pending queue now uses the same version selection rules as dispatch when
an inventory is configured. Filter pending rows to show only matched versions.
A missing, conflicting, already indexed or ineligible version stays reviewable.
No pending row can be dispatched. Without inventory, declared feed quality
continues to guide review.

When sources are configured, local review shows the last refresh time,
schedule and any failed source categories. Refresh on demand once per minute.
The same worker handles periodic and manual checks. No endpoint or credential
can be supplied by the browser. Status resets on restart.

Use `-discover-every 30m` to refresh configured local feed and version
directories as well as subscriptions. The minimum interval is 15 minutes.
Publish complete JSON files by atomic rename. An invalid live inventory
withdraws previous dispatch plans until a complete refresh succeeds.
Local feed imports are atomic per file and preserve decisions.

Alternatively, include both `"height":1080` and `"subtitles":true` in every
entry of one private receiver manifest to derive the version inventory at
startup. Omit both version flags in that case. This works for verified direct
files and 115 Open tasks. Update trusted manifests only while stopped.
The version planner receives no URLs or info hashes.

The loopback candidate dialog accepts up to 100 favorite actors. A matching
cast gets two extra local points once per candidate. It cannot override
quality eligibility. This list is stored in the private database and its
backups. It is excluded from device, remote Web and model inputs. For equal
quality tiers and personal scores, rank by the average of each source's
`(rating - 5) * votes / (votes + 20)` on the 0–10 scale. Unknown or zero
counts contribute no evidence. This tie-break does not grant the 720p
exception or modify a rating. Clear the list to remove the boost.

### Receive a verified file locally

For authorized direct downloads, start the native server with a dedicated
private staging directory and a separate receiver manifest, for example

    luma -local /media/library -staging /media/incoming -feeds /private/feeds -versions /private/versions -receiver-manifest /private/sources.json -receiver-max-bytes 10737418240

Keep the manifest outside the library, staging directory and feed directories.
Use an operator-owned JSON array. For each version, supply the exact opaque
`sourceId`, planned `target`, trusted direct HTTPS `url`, positive integer
`bytes` and lowercase hexadecimal `sha256` from the provider. For example,
replace the illustrative values below with the trusted file's actual details.

    [{"sourceId":"source_1","target":"DEMO-123.mkv","url":"https://media.example/clip.mkv","bytes":6,"sha256":"bef57ec7f53a6d40beb640a780a639c83bc29ac8a9816f1fc6c5c6dcd93c4721"}]

Only explicit local review can start a transfer. The server loads the manifest
at startup and limits the sum of declared sizes to the configured byte budget.
One transfer can run at a time. The browser sees the expected digest and size,
never the source URL. Use HTTPS without credentials, query strings or redirects.
Loopback HTTP is available for a trusted local source. The receiver cannot run
alongside a dispatch webhook or cloud staging. No model or feed supplies URLs.
Keep the review tab open until the transfer finishes. On a verified download
the queue opens the staged preview. Import requires a separate confirmation
and the import settings below.

The server reserves the dispatch before connecting and publishes only the
complete verified file without overwriting an existing path. If the server
stops after publication, restarting with the same manifest verifies the file
locally before accepting it. Failed or interrupted requests remain unresolved
and are never automatically retried. Inspect the destination and the audit
record before taking further action. Review leftover hidden partial files
with the service stopped. The receiver does not process torrents or magnets.

### Submit an approved 115 Open task

This optional integration targets the OpenList v4.2.10 offline download API.
It is disabled by default. Use only media you are authorized to acquire. Enable
the 115 Open tool on the operator-managed OpenList instance first. Use a
dedicated flat staging folder on the 115 Open driver, separate from libraries.
Set the read-only staging options below. Supply a distinct, narrowly scoped
`LUMA_OFFLINE_TOKEN` for an account allowed to write and add offline tasks
in the same folder. Both accounts must resolve the configured path to the
same storage. Do not use a global administrator token.

Pass `-offline-manifest /private/offline.json -offline-max-tasks 5` to allow
up to five entries in this startup manifest. This limit counts entries, not
bytes or provider charges. Use a private JSON array like the following,
substituting a 40-character lowercase hexadecimal BitTorrent v1 info hash
from a permitted source.

    [{"sourceId":"source_1","target":"DEMO-123.mkv","infoHash":"<authorized info hash>","deliveredName":"Original.mkv"}]

For a single inventory and allowlist, include both `height` and `subtitles` on every row. You may supply `magnet` instead of `infoHash`. A magnet must contain one hexadecimal v1 BTIH topic. Luma discards all other parameters and generates a stable source ID if omitted. Never commit manifests or links.

    [{"target":"DEMO-123.mkv","height":1080,"subtitles":true,"magnet":"magnet:?xt=urn:btih:<authorized 40 hex digits>"}]

Start with `-offline-preview /private/offline.json` to check the selections in local Web review without a receiver, storage credentials or task submission. It requires version fields and excludes other inventories and dispatch endpoints. To enable submission later, replace the preview flag with the offline manifest and budget options above and configure staging.

Only the local operator can submit a matching approved plan. The server builds
one magnet from the hash, without tracker parameters, and requests the 115 Open
tool with `delete_never`. No retry is issued by Luma after reservation, including
when the response is lost. OpenList may retry its own queued job. A submission
can consume quota and create multiple files. OpenList controls collision behavior.
Use a dedicated empty folder and check provider limits before confirming.
The directory preflight cannot prevent concurrent changes or detect unexpected
filenames inside a torrent.

Query each submitted job from the review dialog. Only its own stored task ID is
queried. The progress display does not prove delivery. Refresh files to match
the exact top-level name or a single file inside an identically named directory matching the accepted offline receipt. Optional `deliveredName` defaults to the planned
target and must use the same extension. Other nested and multi-file deliveries
require operator review. Luma never renames the cloud source.
Keep the same staging origin and path across restarts. This mode excludes
webhook dispatch and the local verified receiver. Tested against a simulated
API. Live provider behavior still requires a scoped trial.

### Review staging

To review deliveries before indexing, pass `-staging DIRECTORY` on the native
server. Use a dedicated flat directory outside all library roots and mounts.
Only a trusted receiver should publish finished files here, using atomic
rename and a fresh modification time. Never reuse the same size and timestamp
for a replacement. Identity uses the directory, target name, size and mtime,
without hashing video contents. Keep hard links and mount aliases out.
The loopback review dialog offers inline browser playback for a matching
approved, accepted delivery. Reload the queue after delivery. Playback depends
on browser codec support. Staging decisions apply only to that staged version.
They never import files, change library recommendations or expose videos to
paired clients. The server only reads this directory.

For a remote read-only delivery folder, use `-staging-openlist ORIGIN` and
`-staging-dir /incoming` instead of `-staging`. Use HTTPS or HTTP on 127.0.0.1.
Supply a dedicated read-only `LUMA_STAGING_TOKEN` through the service environment.
Keep this directory separate from all library mounts, including aliases.
Only matching approved and accepted deliveries with a positive size and valid
modification time appear in loopback review. Each play or seek obtains a new
listing and proxies the signed OpenList stream. The browser receives no storage
credential or signed URL. A change to size or modification time invalidates
previous decisions. Use a trusted receiver that publishes complete files
atomically and changes the timestamp on replacement. Do not reuse a name with
the same size and timestamp. Listing failures leave the review queue available.
Cloud staging never changes cloud contents. With local import enabled, a confirmed copy reads a full signed stream, checks its declared byte count and rechecks the remote identity before local publication.

To opt into copying a kept delivery into a trusted local library, combine
`-local DIRECTORY -local-rescan -staging DIRECTORY` with
`-staging-import-max-bytes 10737418240` (example limit of 10 GiB per file).
For cloud delivery replace `-staging DIRECTORY` with the read-only OpenList options above. The default is zero, which disables writes. Use a stable private destination
directory on a filesystem supporting hard links. Only Luma should write it.
The loopback operator confirms the exact target and family visibility separately.
Luma checks the decision again after copying and publishes the complete private
copy without replacing a path. The staging original remains independent.
The local review page groups pending candidates by the next decision. A blocked
version takes precedence (missing source, replacement needed, or manual check).
Without a block, unknown height needs more data. Favorite cast, classic and
explicitly rating-qualified items get priority at eligible quality, or a
replacement hint below it. Missing descriptive evidence can be filtered
separately. Counts precede other filters. Groups never approve, archive or
dispatch a candidate. Qualification requires an explicit rule or manual choice.

For newly confirmed imports, private shortlist ranking can use the original
candidate's cast, genres and plot to fill missing fields when learning from
ratings. Only the dedicated private library also displays these fields on
startup and rescan. Existing sidecar fields win. With translation configured,
the private catalog reuses an exact cached translation for the same plot,
endpoint and model. A cache miss displays the original without sending
candidate text for translation. Family catalog metadata stays unchanged.
When a private import has no sidecar poster, the private catalog can also
display a local JPEG from `-candidate-covers`. The image is decoded and
re-encoded on demand, with no remote fallback. Adding a missing cover
requires a rescan. The link requires the same local ID, byte length and modification time. These checks cannot distinguish
a replacement that preserves all three. Earlier imports are never inferred
from filenames alone.

Previously indexed names and completed imports block replay. After an interruption,
check the destination and rescan before retrying. If publishing succeeded but
the database commit failed, the destination is authoritative. With Luma stopped,
review residual hidden `.luma-*.part` files before manual cleanup. They are never
indexed. A local archive decision does not revoke existing playback grants.

On the loopback review page, filter the queue by stage, code or title. When an
accepted target matches exactly one playable file, verify its content in the
player and return to the original candidate. Keep, archive and mark for upgrade
are reversible local decisions. Archive excludes that media ID and other
versions with the same work ID from recommendations. It leaves search and
playback available. Upgrade records a request for a better copy. Neither
action moves files, contacts the receiver, changes ratings or reopens dispatch.
Changing a decision requires the latest review version. A different file ID
with the same name needs a fresh decision. Replacing a file at the same path
retains its ID.

### Reviewing evidence

Before watching, mark a pending candidate as wanted or uninteresting. The follow-up selector lets you apply this signal to cast, genres, both (default), or just this item. Item-only feedback leaves other candidates unchanged. With at least 20 pending items, genre labels found on more than 10% of them are ignored for interest propagation.
Undo the latest home choice directly, or use the wanted, skipped and
unmarked shortcuts to review pending items later. The preference filter
combines with search and rating filters. Only visible eligible rows count
toward a 720p recheck. Wanted items move up within
their quality tier. Skipped items leave the private home shelf but remain
in review. Shared cast and genres give unmarked candidates a small ranking
adjustment while the source candidate is pending. Choices do not change
quality rules, approve downloads or count as a viewing verdict.

In the loopback review dialog, expand a candidate to inspect its cast, genres,
synopsis and individual ratings. Feed records can carry up to eight unique
sources. Scores default to 0–10. Set `"max":5` for a five-point source
or `"max":10` for ten points. Luma normalizes once to 0–10 for storage,
display, ranking and rules. It never guesses the scale from a low score.
An absent vote count is unknown. Zero means a known
count of zero. By default, ratings alone do not grant a quality exception.

For existing pending items, choose a trusted rating source and enter the minimum
score in local Web review. Optionally require a minimum vote count. The 720p recheck button counts only visible
non-classics with a recorded height of 720–1079 and no prior qualification.
Confirmation permanently marks up to 200 matches as rating-qualified in
one transaction. A stale status or failed threshold cancels the batch.
The action records the evidence, leaves decisions pending and does not
save a rule for future imports. A higher minimum later does not revoke
previous qualifications. Version matching still checks the actual source.

To allow 720p when a trusted feed first supplies qualifying ratings, pass
`-rating-rule Survey:8.2:50 -rating-rule Panel:9:100` (example thresholds).
Each rule requires a source, a minimum score and a vote policy. Use `Survey:8.2:any` to explicitly accept scores without vote counts, or leave the Web minimum votes field blank.
One source must meet both inclusive thresholds. Source names ignore case.
Missing counts never qualify under a numeric minimum, even zero. A feed supplies its own source labels, so
configure only trusted inputs. While rules are enabled, the feed's
`qualified` flag is ignored. Explicit manual entries and classic status
remain available. The 720p floor still applies.

Both directory imports and HTTPS discovery record the first matching rule
with the evidence in the local review queue. A match leaves the candidate
pending. It never approves or dispatches a request. Adding ratings to a
pending item without ratings can qualify it. A later import can supply a
missing count if the source and normalized score match. This new evidence
can trigger an enabled rule. Existing counts (including zero), scores,
matches and reviewed items are preserved.

```json
[{"code":"TEST-123","height":1080,"actors":["Example"],"genres":["Mystery"],"plot":"A pilot flies.","ratings":[{"source":"Survey","score":8.3,"votes":120},{"source":"Panel","score":7.1}]}]
```

Candidate translation is disabled by default. To offer it on the local review
page, configure the translation endpoint and model above and add
`-candidate-translation-hourly 6`. The limit accepts 1–60 new attempts per
rolling hour, including failed calls. HTTPS requires `-allow-remote-translation`.
Click Translate to send a synopsis immediately. Only the synopsis is
sent as user content. Opening details does not call the provider. The original
and cached translation remain separate. Protect the local database and its
backups, which can contain both.

## Version matching

Local and STRM movie sidecars can identify a work with a direct `<uniqueid type="imdb">tt1234567</uniqueid>` or `<uniqueid type="tmdb">12345</uniqueid>` child of `<movie>`. Use the same provider on every cut. IMDb takes precedence when both are present. The API exposes a hash for grouping. No provider lookup occurs. Malformed recognized identifiers, conflicting values for one provider and episode sidecars disable grouping. Correct the NFO and rescan. When adding identifiers to an existing library, rescan before renaming or editing synopses so an unambiguous prior group can transfer its favorite.

For movies without a recognized identifier and with an identical trimmed title, four-digit release year and original synopsis of at least 20 characters, the library returns a shared `workId`. This is a metadata heuristic. Correct a mistaken match in the source metadata and rescan. Episodes and incomplete records keep independent identities. A change to the original synopsis can break a match.

Use the version buttons on Web or Android to choose a file. Playback positions, ratings and technical complaints remain file-specific. A favorite applies to all matches and survives a rename if the same metadata is available. On first import an existing favorite on any matching file initializes the shared favorite. Central ranking counts each work once and ignores conflicting taste votes. A different cut never inherits another file's timestamp. Keep a matching SQLite backup before upgrading, since older servers cannot read shared favorites.

### Transfer owner state after renaming one file

Stop the server, back up its SQLite database, and use the same complete
local or STRM scan options you normally use. Run these commands privately.
The first prints names and IDs, including historical records.

```sh
luma -index-only -db library.sqlite -local /media -relink-list
luma -index-only -db library.sqlite -local /media -relink-from OLD_ID -relink-to NEW_ID
luma -index-only -db library.sqlite -local /media -relink-from OLD_ID -relink-to NEW_ID -relink-apply
```

All three commands refresh the index. Only the last transfers owner state.
Confirm both IDs identify the same file yourself. The checks cannot prove
content identity. The old entry must be missing and the destination active
with no existing file state. Source and known work grouping must agree.
If an old index lacks a work mapping it cannot transfer to a grouped movie.
A shared work favorite already follows the work. Independent favorites,
ratings, reasons and progress move together. Revoke affected guest sessions
before transferring, then pair again with the intended selection.
This does not move files, redirect old URLs or grant access. A second rename
can use a fresh destination, but reusing an earlier ID is refused.

On paired Android and TV clients, refresh the library and open the device dialog to find the matching number in the Web device list. Each pairing creates a new number. Signing out locally leaves the server grant in place until it expires or the host revokes it.

## Guest devices

Open pairing on the loopback Web interface. Family pairing shares the entire owner library, history and feedback. For a guest, choose the restricted list **before confirming** the six-digit code. Select 1 to 100 playable files and review the count. Each version is a separate grant. Existing devices keep their current access. To change a grant, disconnect that device and pair it again.

Revoking a device cancels its open media requests. The signed Android player
checks the session when foreground playback opens or resumes and ten seconds
after each check completes, including while paused or buffering. A confirmed
401 closes playback and clears the saved session. Network errors alone do
not sign a device out. Bytes already delivered cannot be recalled.

Guest progress, ratings, favorites and recommendations belong to that device. The server filters file and image requests as well as the catalog. Grants follow file IDs, so replacing content at the same path can make the replacement available. Revoke access before reusing a shared path. Removing the pairing deletes its guest state. Revocation blocks new requests, but cannot recall data already delivered or stop every in-flight response. For recovery, follow [the offline checklist](docs/release.md).

## Measuring recommendations

The loopback Web footer offers optional recommendation statistics. Recording is off by default. Once enabled, only centrally ranked cards that remain at least half visible in the foreground for a continuous second count. A page load counts a card at most once. Opening a dialog or switching away interrupts the timer. Device and guest requests cannot access this endpoint.

The local SQLite database stores a work key, exposure count and whether the work already had progress when first shown. The report uses current family feedback, including later corrections. It shows distinct works, likes among rated suggestions, technical complaints, repeated exposure with a current dislike, and works with no initial progress that now have progress or a rating. These are observations, not proof that a recommendation caused a viewing. Disabling stops recording and retains the sample. Reset clears the sample and disables recording without clearing ratings.

启用设备 HTTPS 后，本机管理页的「连接设备」可复制地址和证书指纹。仅从可信管理页复制，将整行粘贴到 Android 服务器地址栏，核对后获取配对码。连接信息不授予媒体访问权，仍须在管理页确认六位码。
