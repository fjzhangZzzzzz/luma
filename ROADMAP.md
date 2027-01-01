# Luma functional roadmap

The first usable release should let someone find a title, play it, switch devices, rate it and see how that feedback changes later recommendations. Keep the Jellyfin Web visual baseline. Prioritize changes that unblock this workflow over cosmetic refinements.

## Production milestones

1. **Read-only pilot**. Use a dedicated ordinary movie folder. Verify discovery, seek, subtitles, TV feedback and desktop resume after restart. Keep Jellyfin available throughout. Disable the pilot on a wrong match or an access leak.
2. **Household rollout**. Require authenticated access, device revocation and profile isolation before LAN exposure. Exercise a signed client without ADB, a database restore and a rollback. Add episodic content after identity tests pass.
3. **Personalization**. Compare recommendations before and after feedback. Separate playback defects from taste. Keep private libraries disabled until isolation is verified across search, artwork, logs and recommendations.
4. **Automation**. Start with reviewable suggestions. Validate duplicate handling, retry safety and an audit trail before enabling any provider writes. Ship reproducible release artifacts and upgrade instructions.

## 1. A playable library

**Today** · The server scans local, OpenList and signed STRM media, can refresh a dedicated STRM library on a timer and accepts a private Jellyfin catalog. Series metadata drives episode navigation. File IDs still depend on source paths. Metadata-matched films share favorites and offer explicit version selection with separate positions.

**Next** · Record stable external identifiers when available, with manual review for ambiguous matches. Support repeatable imports, refreshing expired links, rescans and explicit version selection. Start with local media and OpenList. Keep direct 115 integration optional until independent application authorization is available.

**Acceptance** · Import two versions of one film and two episodes with the same filename in different directories. Rename a file and replace a version. Favorites stay with the title, episodes retain independent positions and mismatched cuts require confirmation. An expired link recovers without exposing credentials. A failed scan cannot remove records.

## 2. Everyday clients and private access

**Today** · Loopback administration pairs up to eight devices with either family access or an independent guest list and history. Android supports phone and TV with saved sessions and audio/subtitle controls. An optional authenticated TLS web listener is separate from the device API. Web supports local UTF-8 SRT and WebVTT, including timing corrections. Compatibility playback can resume or jump beyond the buffer on seekable sources.

**Next** · Authenticate the host UI before supporting LAN access. Add trusted transport, persistent revocable device sessions, per-profile library boundaries and private search, recommendation and artwork results. Bring audio and subtitle controls into the actual player. Verify both Android phone and TV release builds. Evaluate alternate decoders, remux and transcoding against demonstrated failures.

**Acceptance** · Pair without debugging tools, resume a long title on a second device and revoke it. Check midstream expiry, a cold seek outside the buffer, embedded and external subtitles, multichannel audio and HDR fallback. Verify a restricted profile cannot retrieve another profile's files, images, history or suggestions by URL.

## 3. Learning from feedback

**Today** · Web and Android share server rankings based on actor, genre and explicit story feedback, with local fallbacks. Plot translation is opt-in and cached. The latest rating and reason are persisted. The preview and playback databases remain separate.

**Next** · Store explicit feedback separately from inferred signals and technical issues. Add opt-in translation and structured metadata enrichment with source, model, cost limits and cache invalidation. Review now preserves raw descriptions, source scores and vote counts alongside confirmed candidate translations. Keep the library usable offline.

**Acceptance** · The same profile sees consistent reasons across clients. A subtitle complaint never penalizes cast or genre. Correcting a vote changes the next ranking. Measure likes per rated suggestion, recurring dismissals and discovery of new titles. Report sample sizes.

## 4. Discovery and acquisition

**Today** · Optional local or HTTPS feeds populate a review queue with explainable local ranking before acquisition. Pending review and dispatch share a version chooser. Local actor preferences and vote-weighted rating tie-breaks refine the shortlist. Private receiver manifests can supply an inventory directly. Optional source-specific thresholds use both ratings and vote counts for the 720p exception. A local operator can reconcile an uncertain dispatch using a receiver receipt without replaying it. Approval and undo are audited. A complete live inventory can be subscribed separately. Loopback review supports local and read-only OpenList staging. An optional verified receiver downloads allowlisted direct files into private local staging. A separate OpenList mode submits operator-approved 115 Open tasks and queries individual receipts. A separate confirmation can copy a kept file into a local library. Local refresh and preview decisions support review without restarting the server. Archive hides the matched work from recommendations. Upgrade records intent only. Optional candidate advice is review-only. No provider download or file mutation runs automatically.

**Next** · Verify permitted catalog providers and production storage with scoped credentials. Treat the agent as a planner with scoped tools. Enforce quotas, deduplication, approval boundaries and a durable operation history outside the model.

**Acceptance** · A candidate can reach preview and feedback without a second UI. A duplicate job, failed provider or restart cannot overwrite a file or repeat an acquisition. A rejected candidate stays out of ordinary recommendations unless explicitly reconsidered.

## 5. Distribution and recovery

**Today** · Source builds include a release Android client and offline server archive tooling. The restoration drill checks indexing, playback state, ratings and revoked access. Distribution inventory is tracked separately.

**Next** · Retain native restore and upgrade coverage for all five server targets and extend independent clean-build verification beyond Linux amd64.

**Acceptance** · A new installation can be configured without private infrastructure. Upgrade and restore preserve library mappings, permissions and feedback. Test recovery with no external model available.
