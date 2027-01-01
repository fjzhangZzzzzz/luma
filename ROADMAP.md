# Luma functional roadmap

The first usable release should let someone find a title, play it, switch devices, rate it and see how that feedback changes later recommendations. Keep the Jellyfin Web visual baseline. Prioritize changes that unblock this workflow over cosmetic refinements.

## Production milestones

1. **Read-only pilot**. Use a dedicated ordinary movie folder. Verify discovery, seek, subtitles, TV feedback and desktop resume after restart. Keep Jellyfin available throughout. Disable the pilot on a wrong match or an access leak.
2. **Household rollout**. Require authenticated access, device revocation and profile isolation before LAN exposure. Exercise a signed client without ADB, a database restore and a rollback. Add episodic content after identity tests pass.
3. **Personalization**. Compare recommendations before and after feedback. Separate playback defects from taste. Keep private libraries disabled until isolation is verified across search, artwork, logs and recommendations.
4. **Automation**. Start with reviewable suggestions. Validate duplicate handling, retry safety and an audit trail before enabling any provider writes. Ship reproducible release artifacts and upgrade instructions.

## 1. A playable library

**Today** · The local adapter streams files and reads adjacent metadata. Recursive scanning is opt-in. OpenList can also scan nested folders on request at startup. Playback uses the supplied links. The metadata-only preview has separate IDs and cannot play anything. SQLite keys are derived from the source and path.

**Next** · Separate titles, episodes and file versions. Record stable external identifiers when available, with manual review for ambiguous matches. Support repeatable imports, refreshing expired links, rescans and explicit version selection. Start with local media and OpenList. Keep direct 115 integration optional until independent application authorization is available.

**Acceptance** · Import two versions of one film and two episodes with the same filename in different directories. Rename a file and replace a version. Favorites stay with the title, episodes retain independent positions and mismatched cuts require confirmation. An expired link recovers without exposing credentials. A failed scan cannot remove records.

## 2. Everyday clients and private access

**Today** · The host UI is unauthenticated and loopback-only. The debug Android activity pairs through ADB. A single-file LAN probe is separate from the library. Media3 handles the tested short clips. The subtitle workaround is confined to the probe.

**Next** · Authenticate the host UI before supporting LAN access. Add trusted transport, persistent revocable device sessions, per-profile library boundaries and private search, recommendation and artwork results. Bring audio and subtitle controls into the actual player. Verify both Android phone and TV release builds. Evaluate alternate decoders, remux and transcoding against demonstrated failures.

**Acceptance** · Pair without debugging tools, resume a long title on a second device and revoke it. Check midstream expiry, a cold seek outside the buffer, embedded and external subtitles, multichannel audio and HDR fallback. Verify a restricted profile cannot retrieve another profile's files, images, history or suggestions by URL.

## 3. Learning from feedback

**Today** · The Web client ranks known items by shared actors and genres. The server stores the latest single-user rating and reason. Text preview and playback libraries do not share feedback.

**Next** · Serve recommendations centrally. Store explicit feedback separately from inferred signals and technical issues. Add opt-in translation and structured metadata enrichment with source, model, cost limits and cache invalidation. Keep raw descriptions and source-specific scores and vote counts. Keep the library usable offline.

**Acceptance** · The same profile sees consistent reasons across clients. A subtitle complaint never penalizes cast or genre. Correcting a vote changes the next ranking. Measure likes per rated suggestion, recurring dismissals and discovery of new titles. Report sample sizes.

## 4. Discovery and acquisition

**Today** · No provider discovery, acquisition queue or autonomous agent ships with the prototype.

**Next** · Add permitted catalog providers, candidates without files, explainable shortlists, authorized acquisition, preview storage and explicit keep, archive or upgrade actions. Treat the agent as a planner with scoped tools. Enforce quotas, deduplication, approval boundaries and a durable operation history outside the model.

**Acceptance** · A candidate can reach preview and feedback without a second UI. A duplicate job, failed provider or restart cannot overwrite a file or repeat an acquisition. A rejected candidate stays out of ordinary recommendations unless explicitly reconsidered.

## 5. Distribution and recovery

**Today** · Source builds and debug APKs are development artifacts.

**Next** · Complete dependency and license review before distribution, add clean-build checks, versioned migrations, backup and restore, a guided setup, container packaging and signed clients.

**Acceptance** · A new installation can be configured without private infrastructure. Upgrade and restore preserve library mappings, permissions and feedback. Test recovery with no external model available.
