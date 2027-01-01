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

Each ZIP contains the executable, LICENSE and THIRD-PARTY-NOTICES.txt with
fixed timestamps. The build imports scripts/notices.py to collect the target's
Go notices without running Gradle. See [distribution](distribution.md).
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
integrity and clears two linked devices, one legacy pairing, guest access
lists and guest playback data on the restored copy. The fixture includes
orphan guest rows so cleanup cannot rely solely on a device deletion trigger.
The drill checks for zero remaining rows before committing and after reindexing.
It verifies owner feedback, playback progress, identity and the original
snapshot checksum.
It opens no HTTP listener and accepts no real media or database paths.
Run it on each target OS to qualify that binary. Cross-compiling alone does
not verify runtime behavior.

## Upgrade from a previous release

Keep the previous and candidate ZIPs in separate trusted release directories,
each with its matching SHA256SUMS. From the repository root run

    python scripts/release.py drill cache/server-002 --from-release cache/server-001

The positional directory is the candidate. Both native ZIPs must pass checksum,
layout and attribution checks before either executable runs. The command rejects
identical executables and prints both executable hashes in upgrade order.
Choose the intended versions using your trusted release records. The script
does not infer chronology from directory names.

The previous executable indexes the synthetic library. The drill seeds SQLite
directly, snapshots it, restores to a second database and clears simulated
pairings on the restored copy. The candidate then reindexes the same media
root. The drill checks database integrity, stable identity, favorite, rating,
reason, progress, duration, empty pairing state and an unchanged snapshot.
This verifies the offline recovery path. The drill itself revokes pairings.
It does not test live device authentication, automatic revocation on a normal
upgrade or changes that run only when HTTP listeners start.

## Native Linux smoke test

On a Linux amd64 or arm64 host, run the following from the repository root.
Use a trusted manifest and the matching native ZIP. The first command checks
all five archives when the full set is available. With only the native ZIP,
run the second command alone. It verifies that ZIP before extracting it.

    (cd cache/server-001 && sha256sum -c SHA256SUMS)
    python3 scripts/release.py drill cache/server-001

The native process runs twice with -index-only -local <temporary-media>
-db <temporary-database>. Both invocations exit before starting HTTP or TV
listeners. A successful drill prints PASS linux-amd64 or PASS linux-arm64.
Use an executable temporary filesystem. A noexec mount prevents startup.

## Recovery checklist

For a real recovery, keep media, application configuration and a consistent
SQLite snapshot separately from the release. Preserve the original media root
and relative paths because local IDs depend on them. Start with a separate
restored database and the matching trusted server version. Before starting
any listener, clear only the **offline restored copy** in a single transaction.
Delete all rows from guest_state, device_scopes, linked_devices and paired_device,
in that order. Skip absent tables on older releases. Confirm every existing
table in this list has zero rows before committing. Keep the owner media
table and SQLite sequence counters intact. Preserve the original snapshot.
Pair devices again even on rollback and explicitly regrant guest access.
Verify identity,
feedback and playback before switching. Keep the previous binary and its
matching pre-upgrade snapshot for rollback. This synthetic drill does not
exercise a production backup, decoder, HTTP endpoint or remote storage.
