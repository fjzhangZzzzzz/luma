# Server archives and offline recovery

Use Python 3.10+ with SQLite and a Go toolchain compatible with go.mod. Build from
a reviewed checkout. Populate the module cache with go mod download beforehand.
The build disables module downloads and automatic toolchain selection. Keep the
same Go and Python toolchains, source, dependency versions and build environment
when comparing repeated builds.

From the repository root, choose a **new** output directory for each build.

    python scripts/release.py build cache/server-001
    python scripts/release.py drill cache/server-001

The default matrix covers Linux amd64/arm64, Windows amd64 and macOS amd64/arm64.
Repeat --target to narrow the set, for example

    python scripts/release.py build cache/server-002 --target windows-amd64 --target linux-amd64

Each ZIP contains just the server executable with a fixed archive timestamp.
SHA256SUMS is written after all selected builds finish. Discard incomplete
output. On systems with sha256sum, run sha256sum -c SHA256SUMS in the output
directory to verify all archives. Trust the source of the manifest separately.
Checksums detect corruption and do not authenticate publishers. Never run a
drill using untrusted binaries. No upload, signing, APK or container build is
performed.

The drill needs only Python and a trusted output directory containing the
native archive and manifest. It checks the native checksum and archive layout,
then runs the extracted server with -index-only using a temporary media stub
and a new database. It seeds a favorite, rating, reason and playback position,
uses SQLite backup to snapshot and restore to separate files, checks database
integrity, discards simulated device pairing and verifies its removal, forces reindexing and verifies stable identity and retained state.
It opens no HTTP listener and accepts no real media or database paths.
Run it on each target OS to qualify that binary. Cross-compiling alone does
not verify runtime behavior.

For a real recovery, keep media, application configuration and a consistent
SQLite snapshot separately from the release. Preserve the original media root
and relative paths because local IDs depend on them. Start with a separate
restored database and the matching trusted server version. Before starting
any listener, run DELETE FROM paired_device on the offline restored copy if
that table exists. Commit and confirm zero rows. Pair devices again even on
rollback so a previously revoked session cannot return. Verify identity,
feedback and playback before switching. Keep the previous binary and its
matching pre-upgrade snapshot for rollback. This synthetic drill does not
exercise a production backup, decoder, HTTP endpoint or remote storage.
