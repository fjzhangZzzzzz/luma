"""Export a private Luma catalog from a read-only Jellyfin SQLite transaction.

Use a trusted database with readable WAL files if active. --metadata maps the
snapshot's /config/metadata directory. Without it no images are accessed.
--previous points to an immutable earlier export for same-content hard links.
No STRM file, playback history, user account or network service is opened.
"""
import argparse
from contextlib import closing
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import stat
import tempfile

MOVIES = "/media/Movies"
TV = "/media/TV"
ART = "/config/metadata"
MAX_IMAGE = 8 << 20
MAX_CATALOG = 16 << 20

# Exact path prefixes and media kinds. Check the relative components before
# projecting any other metadata. Only selected IDs reach the cast/image queries.
SELECT = """
SELECT Id, Path, Name, SeriesId, SeriesName, IndexNumber, ParentIndexNumber,
       ProductionYear, Genres, Overview
FROM BaseItems
WHERE ((Path GLOB '/media/Movies/*' AND Type IN ('Movie','MediaBrowser.Controller.Entities.Movies.Movie'))
    OR (Path GLOB '/media/TV/*' AND Type IN ('Episode','MediaBrowser.Controller.Entities.TV.Episode')))
  AND valid_media(Path)
ORDER BY Path
"""
CAST = """
SELECT p.Name FROM PeopleBaseItemMap m JOIN Peoples p ON p.Id=m.PeopleId
WHERE m.ItemId=? AND p.PersonType='Actor'
ORDER BY m.SortOrder,m.ListOrder,p.Name
"""
IMAGES = """
SELECT ImageType, Path FROM BaseItemImageInfos
WHERE ItemId=? AND ImageType IN (0,2) AND Path GLOB '/config/metadata/*.jpg'
ORDER BY ImageType,Path
"""


def relative(path, root):
    if not isinstance(path, str) or not path.startswith(root + "/"):
        return None
    rel = path[len(root) + 1:]
    if any(c in rel for c in "\\:%?#") or any(ord(c) < 32 for c in rel):
        return None
    if any(not p or p.startswith(".") or p.endswith(".") or not p.strip() or (root == ART and p.endswith(" ")) for p in rel.split("/")):
        return None
    return rel


def valid_media(path):
    return bool(isinstance(path, str) and path.lower().endswith(".strm")
                and (relative(path, MOVIES) or relative(path, TV)))


def image_bytes(root, rel):
    # Reject symlinks, junctions and special files throughout the offline tree.
    path = root
    try:
        for part in rel.split("/"):
            path = path / part
            info = path.lstat()
            if stat.S_ISLNK(info.st_mode) or getattr(info, "st_file_attributes", 0) & 0x400:
                return None
        if not stat.S_ISREG(info.st_mode) or info.st_size > MAX_IMAGE:
            return None
        if not path.resolve(strict=True).is_relative_to(root):
            return None
        with path.open("rb") as stream:
            data = stream.read(MAX_IMAGE + 1)
        if len(data) <= MAX_IMAGE and data.startswith(b"\xff\xd8\xff"):
            return data
    except (OSError, ValueError):
        return None


def owners_for(db, row):
    owners = [row["Id"]]
    if row["SeriesId"] and relative(row["Path"], TV):
        series = db.execute("""SELECT Id FROM BaseItems WHERE Id=? AND Path GLOB '/media/TV/*'
                             AND valid_series(Path) AND Type IN ('Series','MediaBrowser.Controller.Entities.TV.Series')""",
                            (row["SeriesId"],)).fetchone()
        if series:
            owners.insert(0, series[0])
    return owners


def artwork(db, owners, key, metadata, previous, stage):
    seen = set()
    for owner in owners:
        for kind, path in db.execute(IMAGES, (owner,)):
            rel = relative(path, ART)
            if kind in seen or not rel:
                continue
            data = image_bytes(metadata, rel)
            if data is None:
                continue
            seen.add(kind)
            name = key + ("-poster.jpg" if kind == 0 else "-backdrop.jpg")
            if previous and image_bytes(previous, name) == data:
                try:
                    os.link(previous / name, stage / name)
                    continue
                except OSError:
                    pass  # Separate filesystems or no hard-link support.
            (stage / name).write_bytes(data)


def movie_keys(db, item_id):
    keys = {}
    for provider, value in db.execute("""
        SELECT lower(ProviderId), ProviderValue FROM BaseItemProviders
        WHERE ItemId=? AND lower(ProviderId) IN ('imdb','tmdb')
    """, (item_id,)):
        pattern = r"tt[0-9]{7,12}" if provider == "imdb" else r"[1-9][0-9]{0,11}"
        if not isinstance(value, str) or not re.fullmatch(pattern, value.strip()):
            raise ValueError("Invalid movie identifier")
        key = sha256(f"movie:{provider}:{value.strip()}".encode()).hexdigest()
        if keys.setdefault(provider, key) != key:
            raise ValueError("Conflicting movie identifiers")
    return keys


def export(database, output, metadata=None, previous=None, movie_ids=False, strm_root=None):
    if strm_root is not None and not Path(strm_root).is_absolute():
        raise ValueError("Expected absolute STRM root")
    database = Path(database).resolve(strict=True)
    if not database.is_file():
        raise ValueError("Expected a SQLite database")
    output = Path(output).absolute()
    if os.path.lexists(output):
        raise FileExistsError("Choose a new output directory")
    if metadata:
        metadata = Path(metadata).resolve(strict=True)
    if previous:
        previous = Path(previous).resolve(strict=True)
    if any(p and not p.is_dir() for p in (metadata, previous)):
        raise ValueError("Expected snapshot directories")
    stage = Path(tempfile.mkdtemp(prefix=".catalog-", dir=output.parent))
    try:
        uri = database.as_uri() + "?mode=ro"
        count = 0
        with closing(sqlite3.connect(uri, uri=True)) as db, (stage / "catalog.json").open("xb") as out:
            db.execute("PRAGMA query_only=ON")
            db.execute("PRAGMA trusted_schema=OFF")
            db.execute("BEGIN")
            db.row_factory = sqlite3.Row
            db.create_function("valid_media", 1, valid_media, deterministic=True)
            db.create_function('valid_series', 1, lambda path: bool(relative(path, TV)), deterministic=True)
            seen = set()
            out.write(b"[")
            for row in db.execute(SELECT):
                root = MOVIES if relative(row["Path"], MOVIES) else TV
                rel = relative(row["Path"], root)
                folder = root if strm_root is None else os.path.normpath(os.path.join(strm_root, root.rsplit("/", 1)[1]))
                key = sha256(f"STRM\0{folder}\0{rel}".encode()).hexdigest()
                if key in seen:
                    raise ValueError("Duplicate STRM identity")
                seen.add(key)
                owners = owners_for(db, row)
                actors = []
                for owner in reversed(owners):
                    actors = [a[0].strip() for a in db.execute(CAST, (owner,)) if a[0] and a[0].strip()]
                    if actors:
                        break
                genres = [g.strip() for g in (row["Genres"] or "").split("|") if g.strip()]
                item = dict(id=key, title=row["Name"] or "", plot=row["Overview"] or "",
                            year=int(row["ProductionYear"] or 0) or "", actors=list(dict.fromkeys(actors)),
                            genres=list(dict.fromkeys(genres)))
                if movie_ids and root == MOVIES:
                    keys = movie_keys(db, row["Id"])
                    if keys:
                        item["movieKeys"] = keys
                if root == TV:
                    item.update(series=row["SeriesName"] or "", season=int(row["ParentIndexNumber"] or 0),
                                episode=int(row["IndexNumber"] or 0))
                if count:
                    out.write(b",")
                out.write(json.dumps(item, ensure_ascii=False, separators=(",", ":")).encode())
                if out.tell() + 1 > MAX_CATALOG:
                    raise ValueError("Catalog exceeds server size limit")
                if metadata:
                    artwork(db, owners, key, metadata, previous, stage)
                count += 1
            out.write(b"]")
        if os.path.lexists(output):
            raise FileExistsError("Output already exists")
        stage.rename(output)
        return count
    finally:
        if stage.exists():
            shutil.rmtree(stage)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("database", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--metadata", type=Path)
    parser.add_argument("--previous", type=Path)
    parser.add_argument("--movie-ids", action="store_true",
                        help="Include hashed IMDb and TMDB identifiers for movies only")
    parser.add_argument("--strm-root", type=Path,
                        help="Absolute Luma mount path on this OS, used only for file identity")
    args = parser.parse_args()
    try:
        print("Exported items:", export(**vars(args)))
    except (OSError, sqlite3.Error, ValueError, TypeError) as error:
        parser.exit(1, f"Catalog export failed ({type(error).__name__}). Check the snapshot and output.\n")
