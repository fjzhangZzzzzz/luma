# Server archives and offline recovery

Use Python 3.10+ with SQLite and a Go toolchain compatible with go.mod. Build from
a reviewed checkout. Populate the module cache with go mod download beforehand.
The build disables module downloads and automatic toolchain selection. Keep the
same Go and Python toolchains, source, dependency versions and build environment
when comparing repeated builds.

Use the drill script from the target release tag. Starting with alpha.19 the
native drill extracts the embedded Jellyfin exporter into a temporary directory,
checks that an existing copy cannot be replaced and exports a synthetic movie
from SQLite. An older archive can still serve as the upgrade baseline.

From the repository root, choose a **new** output directory for each build.

    python scripts/release.py build cache/server-001
    python scripts/release.py drill cache/server-001

During the pilot, build and reproduce default to Linux amd64 and Windows
amd64. Explicit --target arguments replace the defaults. To package the
full matrix after its manual checks pass, use

    python scripts/release.py build cache/server-002 --target linux-amd64 --target windows-amd64 --target linux-arm64 --target darwin-amd64 --target darwin-arm64

Each ZIP contains the executable, LICENSE and THIRD-PARTY-NOTICES.txt with
fixed timestamps. The build imports scripts/notices.py to collect the target's
Go notices without running Gradle. See [distribution](distribution.md).
SHA256SUMS is written after all selected builds finish. Discard incomplete
output. On systems with sha256sum, run sha256sum -c SHA256SUMS in the output
directory to verify all archives. Trust the source of the manifest separately.
Checksums detect corruption and do not authenticate publishers. Never run a
drill using untrusted binaries. No upload, signing, APK or container build is
performed.

The drill needs Python and a trusted output directory containing the native
archive and manifest. The candidate must support the native setup, backup and
restore commands. Both setup and configuration replay accept a final
-index-only option to build the index and exit without opening a listener.

    luma setup /private/local.json -index-only
    luma -config /private/local.json -index-only

The option applies only to this invocation. The drill answers the setup
prompts for a temporary synthetic media directory and checks the generated
configuration, private permissions on Unix and reindexing from saved settings.
It exercises the extracted executable's backup and restore commands. It
independently checks the SHA256SUMS entry, SQLite integrity, stable file IDs,
shared favorites, ratings and resume positions. Device access, guest scopes
and guest playback records must be absent immediately after restore and after
reindexing. The original database and snapshot must remain byte-identical.
The candidate executable also backs up a separate synthetic private library,
restores it without feeds, checks that family indexing is refused, and
reindexes it offline in private mode. Candidate metadata, actor preferences,
wanted, skipped and cleared choices and preview feedback must survive.
This private check uses the candidate only, including during upgrade drills.
Run on each target OS to qualify that native executable.

## Upgrade from a previous release

Keep the previous and candidate ZIPs in separate trusted release directories,
each with its matching SHA256SUMS. From the repository root run

    python scripts/release.py drill cache/server-002 --from-release cache/server-001

The positional directory is the candidate. Both native ZIPs must pass checksum,
layout and attribution checks before either executable runs. The command rejects
identical executables and prints both executable hashes in upgrade order.
Choose the intended versions using your trusted release records. The script
does not infer chronology from directory names.

The previous executable only needs the original -index-only interface. It
creates the synthetic library. Python seeds owner feedback, device records
and orphan guest rows directly in that test database. The candidate backs
up the previous schema, restores to a fresh directory, then runs setup and
-config with -index-only against the restored copy. The drill checks that a
legacy file favorite initializes the work favorite or that an existing shared
favorite survives independently of the file flag. Pairing cleanup comes from
the candidate's restore command. The drill does not test live authentication,
automatic revocation on in-place upgrades or listener-only migrations.

## Native CI checks

During rapid iteration, pull requests and main pushes run synthetic checks.
New commits cancel superseded PR runs. For a server-only pilot, run focused
local tests and build with --target linux-amd64. Publish the verified Linux
archive and checksums from the tested commit. Keep the existing Android
client when its code and protocol are unchanged. Run Verify manually for
container and native Linux amd64 and Windows amd64 recovery checks. Select
the full option to include Linux arm64 and both macOS architectures before
publishing those archives. The workflow runs each selected target on its native host. It runs both a clean restore and an upgrade using a synthetic
library initialized by alpha.13. CI pins the SHA-256 of that release's checksum
manifest. The drill verifies the ZIP against the manifest before executing it.
When changing the baseline, review the release and update both the URL and the
manifest digest together. Never select the latest release implicitly.
Only Linux amd64 also compares independent clean builds. These checks cover the
CLI and SQLite, without testing playback or live credentials.

## Native Linux smoke test

On a Linux amd64 or arm64 host, run the following from the repository root.
Use a trusted manifest and the matching native ZIP. The first command checks
all archives listed in the manifest. With only the native ZIP,
run the second command alone. It verifies that ZIP before extracting it.

    (cd cache/server-001 && sha256sum -c SHA256SUMS)
    python3 scripts/release.py drill cache/server-001

All invocations use synthetic files and exit before starting HTTP or TV
listeners. A successful drill prints PASS linux-amd64 or PASS linux-arm64.
Use an executable temporary filesystem. A noexec mount prevents startup.

## Back up and restore a standalone installation

The server binary includes both commands. Use a trusted local filesystem and
an existing private parent directory outside the media tree. Choose a fresh
output directory each time. Set restrictive access on the parent, especially
on Windows where permissions are inherited. Replace the example paths with
your actual database and storage locations.

    luma backup -db "/private/state/library.sqlite" -out "/private/pre-upgrade"
    luma restore -from "/private/pre-upgrade" -out "/private/recovered"

Backup opens the source read-only and uses SQLite VACUUM INTO to capture a
consistent committed view, including committed WAL transactions. A busy
database can delay or fail the operation. For a cutover, stop new writes
before the final snapshot. The commands run without starting listeners or
contacting providers. They refuse existing destinations and symbolic links
as source files. Use a new output name after an interrupted command.

Keep library.sqlite and SHA256SUMS together. The backup is **unencrypted**
and includes private history, device credentials in digest form and guest
data. Keep it access-controlled. Do not start Luma against the backup.
SHA256SUMS detects corruption only. Restore only from a trusted snapshot.
Store media, configuration, TLS material and the matching binary separately.

Restore hashes the copied bytes before opening them, checks SQLite integrity,
then clears guest_state, device_scopes, linked_devices and paired_device in one
transaction on the restored copy. Absent legacy tables are skipped. Device
table names follow SQLite's case-insensitive lookup. Restore rejects views or
virtual tables in their place and rejects unexpected triggers before cleanup.
Keep the original snapshot intact if this check fails. Restore also checks
that no access rows remain and rechecks database integrity. Owner favorites,
ratings, playback progress and device ID counters remain intact.

Before switching, stop the old process. Use the original media root and relative
paths to preserve IDs. For an offline local-only check run

    luma -index-only -local "/original/videos" -db "/private/recovered/library.sqlite"

For a private database use the dedicated private root and mode instead.
Keep the restored database separate from the live database and the snapshot.
Offline indexing does not require a password, TLS key, feeds or model access.

    luma -private-library -index-only -web-port 18198 -local "/original/.luma-private" -db "/private/recovered/library.sqlite"

Retain the original recursive setting. After validation, change the database
path in the local configuration or startup arguments to the recovered file.
Check the library, favorites, feedback and resume positions. Pair devices
again and explicitly regrant guest access. For rollback, restore the original
pre-upgrade snapshot to another new directory and use the matching old binary.
The synthetic drill covers database recovery and leaves live authentication,
decoding and external storage for separate checks.
