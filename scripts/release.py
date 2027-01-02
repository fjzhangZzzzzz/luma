"""Build Luma server ZIPs or rehearse offline recovery with a trusted native ZIP."""
import argparse
from contextlib import closing
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import sqlite3
import subprocess
import sys
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
PILOT_TARGETS = ("linux-amd64", "windows-amd64")
TARGETS = PILOT_TARGETS + ("linux-arm64", "darwin-arm64", "darwin-amd64")


def executable(target):
    return "luma.exe" if target.startswith("windows-") else "luma"


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build(out, targets):
    from notices import server_notices
    license_text = (ROOT / "LICENSE").read_text(encoding="utf8").encode()
    if b"Apache License" not in license_text or b"Version 2.0" not in license_text:
        raise RuntimeError("Expected project Apache 2.0 license")
    out.mkdir(parents=True, exist_ok=False)
    manifest = []
    with tempfile.TemporaryDirectory() as tmp:
        for target in targets:
            system, arch = target.split("-")
            env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0",
                       GOWORK="off", GOFLAGS="", GOPROXY="off", GOTOOLCHAIN="local")
            name = executable(target)
            binary = Path(tmp) / name
            subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-mod=readonly",
                            "-o", str(binary), "./cmd/luma"], cwd=ROOT, env=env, check=True)
            archive = out / f"luma-{target}.zip"
            with zipfile.ZipFile(archive, "x") as z:
                files = [(name, binary.read_bytes(), 0o100755), ("LICENSE", license_text, 0o100644),
                         ("THIRD-PARTY-NOTICES.txt", server_notices([target]).encode(), 0o100644)]
                for filename, content, mode in files:
                    entry = zipfile.ZipInfo(filename)
                    entry.create_system = 3
                    entry.external_attr = mode << 16
                    z.writestr(entry, content, compress_type=zipfile.ZIP_DEFLATED)
            manifest.append(f"{digest(archive)}  {archive.name}\n")
            print(archive, flush=True)
    (out / "SHA256SUMS").write_bytes("".join(manifest).encode("ascii"))


def server_sources():
    # Only copy tracked server inputs. Never copy .git, the output tree, local
    # configuration, or unrelated working files into the build directories.
    files = subprocess.check_output(
        ["git", "ls-files", "-z", "--", "go.mod", "go.sum", "LICENSE",
         "scripts/release.py", "scripts/notices.py", "scripts/exporter.go",
         "scripts/jellyfin_catalog.py", "cmd/luma", "internal"], cwd=ROOT)
    sources = {}
    for entry in files.split(b"\0"):
        if not entry:
            continue
        rel = Path(entry.decode("utf8"))
        if rel.parts[0] in ("cmd", "internal") and (
                rel.name.endswith("_test.go") or (rel.suffix != ".go" and
                rel.as_posix() not in ("cmd/luma/home.html", "cmd/luma/recommend.js", "cmd/luma/subtitles.js"))):
            continue
        path = ROOT / rel
        if path.resolve() != path or not path.is_file():
            raise RuntimeError(f"Not a regular release input: {rel}")
        sources[rel] = path.read_bytes()
    return sources


def verify_rebuild(first, second, targets):
    names = [f"luma-{target}.zip" for target in targets]
    expected = set(names + ["SHA256SUMS"])
    for out in (first, second):
        if ({p.name for p in out.iterdir()} != expected
                or any(p.is_symlink() or not p.is_file() for p in out.iterdir())):
            raise RuntimeError("Unexpected or missing build outputs")
        manifest = "".join(f"{digest(out / name)}  {name}\n" for name in names)
        if (out / "SHA256SUMS").read_bytes() != manifest.encode("ascii"):
            raise RuntimeError("Incorrect release manifest")
    for name in names + ["SHA256SUMS"]:
        if (first / name).read_bytes() != (second / name).read_bytes():
            raise RuntimeError(f"Non-reproducible build: {name}")


def reproduce(targets):
    sources = server_sources()
    with tempfile.TemporaryDirectory(prefix="luma-repro-") as tmp:
        outputs = []
        for directory in ("a", "second checkout"):
            root = Path(tmp).resolve() / directory
            for rel, content in sources.items():
                path = root / rel
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_bytes(content)
            # Share only the offline module cache. A different GOCACHE and
            # process prevent the second run from reusing compiled packages.
            env = dict(os.environ, GOCACHE=str(root / "cache"), GOPROXY="off",
                       GOTOOLCHAIN="local", GONOPROXY="none", GOCACHEPROG="", PYTHONUTF8="1")
            options = [arg for target in targets for arg in ("--target", target)]
            subprocess.run([sys.executable, "-B", "scripts/release.py", "build", "out", *options],
                           cwd=root, env=env, check=True)
            outputs.append(root / "out")
        verify_rebuild(*outputs, targets)
        print("PASS independent source directories and Go caches, identical ZIPs and SHA256SUMS")
        print((outputs[0] / "SHA256SUMS").read_text("ascii"), end="")


def run_native(binary, base, *args, answers=b"", stderr=None):
    subprocess.run([str(binary), *args], cwd=base, check=True, timeout=15,
                   input=answers, stdout=subprocess.PIPE, stderr=stderr,
                   env={k: v for k, v in os.environ.items()
                        if k.upper() in ("SYSTEMROOT", "WINDIR", "TMP", "TEMP", "TMPDIR")})


def indexed_id(db):
    with closing(sqlite3.connect(db.as_uri() + "?mode=ro", uri=True)) as conn:
        rows = conn.execute("SELECT id,name FROM media").fetchall()
        if len(rows) != 1 or rows[0][1] != "fixture.mp4":
            raise RuntimeError("Synthetic library was not indexed")
        return rows[0][0]


def setup_index(binary, media, db):
    base = media.parent
    config = base / "local.json"
    answers = f"{media}\ny\n{db}\n18196\n".encode()
    run_native(binary, base, "setup", config, "-index-only", answers=answers)
    expected = {"local": str(media), "recursive": True, "db": str(db), "webPort": 18196}
    if json.loads(config.read_bytes()) != expected:
        raise RuntimeError("Setup did not preserve local settings")
    if os.name != "nt" and config.stat().st_mode & 0o077:
        raise RuntimeError("Setup configuration is not private")
    stable_id = indexed_id(db)
    with closing(sqlite3.connect(db)) as conn:
        conn.execute("UPDATE media SET name='stale'")
        conn.commit()
    run_native(binary, base, "-config", config, "-index-only")
    if indexed_id(db) != stable_id:
        raise RuntimeError("Reloaded configuration changed media identity")
    return stable_id


# Inspect without modifying the result of the native restore command.
# A legacy snapshot may contain only a subset of these tables.
PAIRING_TABLES = ("guest_state", "device_scopes", "linked_devices", "paired_device")


def pairing_tables(conn):
    present = {row[0] for row in conn.execute("SELECT name FROM sqlite_master WHERE type='table'")}
    return [table for table in PAIRING_TABLES if table in present]


def pairing_counts(conn):
    return {table: conn.execute(f"SELECT count(*) FROM {table}").fetchone()[0]
            for table in pairing_tables(conn)}


def unpack_native(out, target, directory):
    archive = out / f"luma-{target}.zip"
    data = archive.read_bytes()
    checksum = hashlib.sha256(data).hexdigest()
    lines = (out / "SHA256SUMS").read_text("ascii").splitlines()
    matches = [line for line in lines if line.endswith("  " + archive.name)]
    if matches != [f"{checksum}  {archive.name}"]:
        raise RuntimeError("Native archive checksum mismatch or duplicate entry")
    directory.mkdir()
    binary = directory / executable(target)
    with zipfile.ZipFile(io.BytesIO(data)) as z:
        if z.namelist() != [binary.name, "LICENSE", "THIRD-PARTY-NOTICES.txt"]:
            raise RuntimeError("Unexpected archive contents")
        license_text = z.read("LICENSE")
        notices = z.read("THIRD-PARTY-NOTICES.txt")
        if (b"Apache License" not in license_text or b"Version 2.0" not in license_text
                or b"--- Go " not in notices or b"modernc.org/sqlite@" not in notices):
            raise RuntimeError("Missing project license or server attributions")
        binary.write_bytes(z.read(binary.name))
    binary.chmod(0o700)
    return binary


def drill_exporter(binary, base):
    run_native(binary, base, "jellyfin-exporter")
    tool = base / "jellyfin_catalog.py"
    source = tool.read_bytes()
    tool.write_bytes(b"existing")
    try:
        run_native(binary, base, "jellyfin-exporter", stderr=subprocess.PIPE)
    except subprocess.CalledProcessError as error:
        if error.returncode != 1 or tool.read_bytes() != b"existing":
            raise RuntimeError("Exporter collision check failed") from error
    else:
        raise RuntimeError("Existing exporter overwritten")
    tool.write_bytes(source)
    db = base / "synthetic.db"
    with closing(sqlite3.connect(db)) as conn:
        conn.executescript("""
            CREATE TABLE BaseItems(Id,Path,Type,Name,SeriesId,SeriesName,IndexNumber,
                ParentIndexNumber,ProductionYear,Genres,Overview);
            CREATE TABLE Peoples(Id,Name,PersonType);
            CREATE TABLE PeopleBaseItemMap(PeopleId,ItemId,SortOrder,ListOrder);
            CREATE TABLE BaseItemProviders(ItemId,ProviderId,ProviderValue);
            INSERT INTO BaseItems(Id,Path,Type,Name)
                VALUES(1,'/media/Movies/example.strm','Movie','Example');
            INSERT INTO BaseItemProviders VALUES(1,'Imdb','tt1234567');
        """)
    subprocess.run([sys.executable, "-I", "-B", tool, db, "catalog", "--movie-ids",
                    "--strm-root", base / "mount"], cwd=base, check=True, timeout=15)
    rows = json.loads((base / "catalog" / "catalog.json").read_bytes())
    key = hashlib.sha256(b"movie:imdb:tt1234567").hexdigest()
    if len(rows) != 1 or rows[0]["movieKeys"] != {"imdb": key}:
        raise RuntimeError("Bundled movie identity export failed")


def drill_private(binary, base):
    media = base / ".luma-private"
    media.mkdir()
    feed = base / "private-feed"
    feed.mkdir()
    (feed / "fixture.json").write_text(json.dumps([
        {"code": "DEMO-1", "height": 1080, "actors": ["Example"], "plot": "Fixture"},
        {"code": "DEMO-2", "height": 720, "genres": ["Mystery"]},
        {"code": "DEMO-3", "height": 1080, "actors": ["Another"]},
    ]), encoding="utf-8")
    source = base / "private.sqlite"
    args = ("-private-library", "-index-only", "-web-port", "18198", "-local", media)
    run_native(binary, base, *args, "-db", source, "-feeds", feed)
    with closing(sqlite3.connect(source)) as conn:
        conn.executescript("""
            UPDATE review_actors SET actors='["Example"]',version=1 WHERE id=1;
            INSERT INTO candidate_interest(candidate,choice,version)
                SELECT id,CASE code WHEN 'DEMO-1' THEN 'want' WHEN 'DEMO-2' THEN 'skip' ELSE '' END,
                       CASE code WHEN 'DEMO-3' THEN 2 ELSE 1 END FROM candidates;
            UPDATE candidates SET status='approved' WHERE code='DEMO-3';
            INSERT INTO preview_taste(candidate,rating,reason,version)
                SELECT id,'like','story',1 FROM candidates WHERE code='DEMO-3';
        """)

    def evidence(path):
        with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as conn:
            return [conn.execute(f"SELECT * FROM {table} ORDER BY 1").fetchall()
                    for table in ("private_library", "candidates", "candidate_features",
                                  "review_actors", "candidate_interest", "preview_taste")]

    expected = evidence(source)
    if [len(rows) for rows in expected] != [0, 3, 3, 1, 3, 1]:
        raise RuntimeError("Incomplete private review fixture")
    snapshot, restored = base / "private-backup", base / "private-restore"
    run_native(binary, base, "backup", "-db", source, "-out", snapshot)
    run_native(binary, base, "restore", "-from", snapshot, "-out", restored)
    recovered = restored / "library.sqlite"
    if evidence(recovered) != expected:
        raise RuntimeError("Private state lost during restore")
    family = base / "family-check"
    family.mkdir()
    try:
        run_native(binary, base, "-index-only", "-local", family, "-db", recovered,
                   stderr=subprocess.PIPE)
    except subprocess.CalledProcessError as error:
        if b"Cannot initialize library database" not in error.stderr:
            raise RuntimeError("Unexpected family index failure") from error
    else:
        raise RuntimeError("Family mode accepted a private restore")
    run_native(binary, base, *args, "-db", recovered)
    if any(evidence(path) != expected for path in (source, snapshot / "library.sqlite", recovered)):
        raise RuntimeError("Private review state changed on reindex")
    print("PASS private restore, family isolation, actor, interest and preview feedback retention")


def drill(out, previous=None):
    machine = platform.machine().lower()
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(machine, machine)
    target = platform.system().lower() + "-" + arch
    if target not in TARGETS:
        raise RuntimeError("Unsupported native target")
    with tempfile.TemporaryDirectory() as tmp:
        base = Path(tmp).resolve()
        binary = unpack_native(out, target, base / "current")
        drill_exporter(binary, base)
        drill_private(binary, base)
        initial = binary
        if previous is not None:
            initial = unpack_native(previous, target, base / "previous")
            if digest(initial) == digest(binary):
                raise RuntimeError("Upgrade requires two distinct native executables")
            print("Upgrade executable SHA256:", digest(initial), "->", digest(binary))
        media = base / "media"
        media.mkdir()
        (media / "fixture.mp4").write_bytes(b"synthetic indexing fixture")
        original = base / "original.sqlite"
        (media / "fixture.nfo").write_text(
            "<movie><title>Example</title><year>2024</year>"
            "<plot>A synthetic story about an orbital rescue.</plot></movie>", encoding="utf8")
        if previous is not None:
            # Only this step uses the old executable. It need not support setup or recovery.
            run_native(initial, base, "-index-only", "-local", media, "-db", original)
            stable_id = indexed_id(original)
        else:
            stable_id = setup_index(binary, media, original)
        snapshot = base / "snapshot" / "library.sqlite"
        restored = base / "restored" / "library.sqlite"
        with closing(sqlite3.connect(original)) as src:
            src.execute("UPDATE media SET favorite=1,rating='like',reason='story',position=12,duration=90")
            has_work = src.execute(
                "SELECT 1 FROM sqlite_master WHERE type='table' AND name='work_favorites'"
            ).fetchone() is not None
            if has_work:
                # A missing shared favorite must not pass through fallback to the file flag.
                src.execute("UPDATE media SET favorite=0")
                src.execute("UPDATE work_favorites SET favorite=1")
            src.execute("CREATE TABLE IF NOT EXISTS linked_devices("
                        "id INTEGER PRIMARY KEY AUTOINCREMENT,"
                        "digest BLOB UNIQUE NOT NULL CHECK(length(digest)=32),expires INTEGER NOT NULL)")
            src.executemany("INSERT INTO linked_devices(digest,expires) VALUES(?,4102444800)",
                            [(bytes([n]) * 32,) for n in (1, 2)])
            src.execute("CREATE TABLE IF NOT EXISTS paired_device(id INTEGER PRIMARY KEY CHECK(id=1),"
                        "digest BLOB NOT NULL, expires INTEGER NOT NULL)")
            src.execute("INSERT INTO paired_device VALUES(1,zeroblob(32),4102444800)")
            src.execute("CREATE TABLE IF NOT EXISTS device_scopes(device INTEGER PRIMARY KEY,ids TEXT NOT NULL)")
            src.execute("CREATE TABLE IF NOT EXISTS guest_state("
                        "device INTEGER NOT NULL,id TEXT NOT NULL,favorite INTEGER NOT NULL DEFAULT 0,"
                        "rating TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '',"
                        "position REAL NOT NULL DEFAULT 0,duration REAL NOT NULL DEFAULT 0,"
                        "updated INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(device,id))")
            # Device 2 has a guest grant. Device 99 simulates stale orphan data.
            for device in (2, 99):
                src.execute("INSERT INTO device_scopes(device,ids) VALUES(?,?)",
                            (device, json.dumps([stable_id])))
                src.execute("INSERT INTO guest_state(device,id,rating,position,duration) "
                            "VALUES(?,?,'dislike',45,90)", (device, stable_id))
            src.commit()
        source_before = digest(original)
        run_native(binary, base, "backup", "-db", original, "-out", snapshot.parent)
        before = digest(snapshot)
        manifest = snapshot.parent / "SHA256SUMS"
        expected_sum = f"{before}  library.sqlite\n".encode()
        if manifest.read_bytes() != expected_sum:
            raise RuntimeError("Incorrect native backup checksum")
        with closing(sqlite3.connect(snapshot.as_uri() + "?mode=ro", uri=True)) as backup:
            counts = pairing_counts(backup)
            if counts != {"guest_state": 2, "device_scopes": 2, "linked_devices": 2, "paired_device": 1}:
                raise RuntimeError("Incomplete synthetic pairing fixture")
        run_native(binary, base, "restore", "-from", snapshot.parent, "-out", restored.parent)
        with closing(sqlite3.connect(restored)) as dst:
            if pairing_counts(dst) != dict.fromkeys(counts, 0):
                raise RuntimeError("Native restore did not revoke guest and device access")
            if dst.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
                raise RuntimeError("SQLite integrity check failed")
            dst.execute("UPDATE media SET name='stale'")
            dst.commit()
        if previous is not None:
            recovered_id = setup_index(binary, media, restored)
        else:
            run_native(binary, base, "-index-only", "-local", media, "-db", restored)
            recovered_id = indexed_id(restored)
        if recovered_id != stable_id:
            raise RuntimeError("Media identity changed")
        with closing(sqlite3.connect(restored)) as conn:
            if conn.execute("PRAGMA integrity_check").fetchall() != [("ok",)]:
                raise RuntimeError("SQLite integrity check failed after reindexing")
            if any(pairing_counts(conn).values()):
                raise RuntimeError("Restored device or guest data survived reindexing")
            rows = conn.execute("SELECT favorite,rating,reason,position,duration FROM media").fetchall()
            if rows != [(int(not has_work), "like", "story", 12, 90)]:
                raise RuntimeError("Feedback or playback position lost")
            if conn.execute("SELECT favorite FROM work_favorites").fetchall() != [(1,)]:
                raise RuntimeError("Shared work favorite lost")
        if digest(original) != source_before or digest(snapshot) != before or manifest.read_bytes() != expected_sum:
            raise RuntimeError("Source database or pre-upgrade snapshot changed")
    print("PASS", target, "upgrade" if previous is not None else "recovery",
          "native setup, config, backup, restore, pairing and guest cleanup, owner feedback retention")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    subs = parser.add_subparsers(dest="action", required=True)
    package = subs.add_parser("build")
    package.add_argument("out", type=Path)
    package.add_argument("--target", action="append", choices=TARGETS)
    repeat = subs.add_parser("reproduce", help="Rebuild tracked working tree inputs twice offline and compare every byte")
    repeat.add_argument("--target", action="append", choices=TARGETS)
    restore = subs.add_parser("drill")
    restore.add_argument("out", type=Path)
    restore.add_argument("--from-release", type=Path, metavar="PREVIOUS",
                         help="Seed the synthetic database with a different trusted native release")
    args = parser.parse_args()
    if args.action == "build":
        build(args.out, list(dict.fromkeys(args.target or PILOT_TARGETS)))
    elif args.action == "reproduce":
        reproduce(list(dict.fromkeys(args.target or PILOT_TARGETS)))
    else:
        drill(args.out, args.from_release)
