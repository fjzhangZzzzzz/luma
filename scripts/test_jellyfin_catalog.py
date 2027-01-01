from hashlib import sha256
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest

from jellyfin_catalog import export


class ExportTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.db = self.root / "synthetic.sqlite"
        self.art = self.root / "metadata"
        self.art.mkdir()
        self.out = self.root / "published"
        self.conn = sqlite3.connect(self.db)
        self.addCleanup(self.conn.close)
        self.conn.executescript("""
            PRAGMA journal_mode=WAL;
            PRAGMA wal_autocheckpoint=0;
            CREATE TABLE BaseItems(Id PRIMARY KEY,Type,Path,Name,SeriesId,SeriesName,IndexNumber,
                                 ParentIndexNumber,ProductionYear,Genres,Overview);
            CREATE TABLE Peoples(Id,Name,PersonType);
            CREATE TABLE PeopleBaseItemMap(PeopleId,ItemId,SortOrder,ListOrder);
            CREATE TABLE BaseItemImageInfos(ItemId,ImageType,Path);
            INSERT INTO BaseItems VALUES
                (1,'Movie','/media/Movies/电影/A.strm','Film',NULL,NULL,NULL,NULL,2024,'Drama|Action|Drama','Synopsis'),
                (2,'MediaBrowser.Controller.Entities.TV.Episode','/media/TV/B.strm','Pilot',3,'Show',2,1,NULL,NULL,NULL),
                (3,'Series','/media/TV/Show','Show',NULL,NULL,NULL,NULL,NULL,NULL,NULL);
            INSERT INTO Peoples VALUES(1,'Second','Actor'),(2,'First','Actor'),(3,'Excluded','Director');
            INSERT INTO PeopleBaseItemMap VALUES(1,1,1,2),(2,1,1,1),(3,1,0,0);
            INSERT INTO BaseItemImageInfos VALUES(1,0,'/config/metadata/a.jpg'),(3,2,'/config/metadata/b.jpg');
        """)
        self.movie = sha256("STRM\0/media/Movies\0电影/A.strm".encode()).hexdigest()
        self.episode = sha256(b"STRM\0/media/TV\0B.strm").hexdigest()

    def test_custom_mount_identity(self):
        mount = self.root / "unmounted"
        export(self.db, self.out, strm_root=mount)
        text = (self.out / "catalog.json").read_text()
        film, episode = json.loads(text)
        for row, folder, rel in [(film, "Movies", "电影/A.strm"), (episode, "TV", "B.strm")]:
            self.assertEqual(row["id"], sha256(f"STRM\0{mount / folder}\0{rel}".encode()).hexdigest())
        self.assertNotIn("unmounted", text)
        self.assertFalse(mount.exists())
        with self.assertRaises(ValueError):
            export(self.db, self.root / "invalid", strm_root="relative")

    def test_movie_keys_are_opt_in_and_scoped(self):
        self.conn.executescript("""
            CREATE TABLE BaseItemProviders(ItemId,ProviderId,ProviderValue);
            INSERT INTO BaseItemProviders VALUES(1,'Imdb','tt1234567'),(1,'Tmdb','42'),
                (1,'Other','ignore'),(2,'Imdb','bad'),(3,'Tmdb','bad'),(4,'Imdb','bad');
            INSERT INTO BaseItems(Id,Type,Path) VALUES(4,'Movie','/media/Other/test.strm');
        """)
        export(self.db, self.out)
        self.assertNotIn("movieKeys", (self.out / "catalog.json").read_text())
        dest = self.root / "with-ids"
        export(self.db, dest, movie_ids=True)
        text = (dest / "catalog.json").read_text()
        film, episode = json.loads(text)
        self.assertNotIn("tt1234567", text)
        self.assertNotIn("movieKeys", episode)
        self.assertEqual(film["movieKeys"], {
            "imdb": sha256(b"movie:imdb:tt1234567").hexdigest(),
            "tmdb": sha256(b"movie:tmdb:42").hexdigest(),
        })
        for value in ("tt7654321", "invalid"):
            self.conn.execute("INSERT INTO BaseItemProviders VALUES(1,'IMDB',?)", (value,))
            self.conn.commit()
            with self.assertRaises(ValueError):
                export(self.db, self.root / "failed", movie_ids=True)
            self.assertFalse((self.root / "failed").exists())
            self.conn.execute("DELETE FROM BaseItemProviders WHERE ProviderId='IMDB'")

    def test_live_transaction_and_scope(self):
        paths = ["/media/AV/Other.strm", "/media/EroticMovies/X.strm", "/media/MoviesX/X.strm",
                 "/media/Movies/../Other/X.strm", "/media/Movies/a\\b.strm", "/media/Movies/.hidden/X.strm",
                 "/media/Movies/X.mp4", "/media/TV/wrong-kind.strm", "/media/Movies//x.strm"]
        self.conn.executemany("INSERT INTO BaseItems(Id,Type,Path) VALUES(?,'Movie',?)", enumerate(paths, 5))
        self.conn.execute("UPDATE BaseItems SET Name='WAL title' WHERE Id=1")
        self.conn.commit()
        self.conn.execute("UPDATE BaseItems SET Name='uncommitted' WHERE Id=1")
        self.assertEqual(export(self.db, self.out), 2)
        film, episode = json.loads((self.out / "catalog.json").read_bytes())
        self.assertEqual(film, dict(id=self.movie, title="WAL title", plot="Synopsis", year=2024,
                                    actors=["First", "Second"], genres=["Drama", "Action"]))
        self.assertEqual(episode["id"], self.episode)
        self.assertEqual((episode["series"], episode["season"], episode["episode"]), ("Show", 1, 2))
        self.assertEqual(len(list(self.out.iterdir())), 1)
        with self.assertRaises(FileExistsError):
            export(self.db, self.out)

    def test_hard_link_and_changed_image(self):
        (self.art / "a.jpg").write_bytes(b"\xff\xd8\xffa")
        (self.art / "b.jpg").write_bytes(b"\xff\xd8\xffb")
        export(self.db, self.out, self.art)
        second = self.root / "second"
        (self.art / "b.jpg").write_bytes(b"\xff\xd8\xffchanged")
        export(self.db, second, self.art, self.out)
        poster = self.movie + "-poster.jpg"
        backdrop = self.episode + "-backdrop.jpg"
        self.assertTrue((second / poster).samefile(self.out / poster))
        self.assertFalse((second / backdrop).samefile(self.out / backdrop))
        self.assertEqual((self.out / backdrop).read_bytes(), b"\xff\xd8\xffb")

    def test_invalid_artwork(self):
        (self.root / "outside.jpg").write_bytes(b"\xff\xd8\xffsecret")
        (self.art / "a.jpg").write_bytes(b"html")
        with (self.art / "b.jpg").open("wb") as stream:
            stream.write(b"\xff\xd8\xff")
            stream.truncate((8 << 20) + 1)
        self.conn.execute("INSERT INTO BaseItemImageInfos VALUES(1,2,'/config/metadata/../outside.jpg')")
        self.conn.commit()
        export(self.db, self.out, self.art)
        self.assertFalse(list(self.out.glob("*.jpg")))

    def test_failed_export_does_not_publish(self):
        self.conn.execute("INSERT INTO BaseItems(Id,Type,Path) VALUES(4,'Episode','/media/TV/B.strm')")
        self.conn.commit()
        with self.assertRaises(ValueError):
            export(self.db, self.out)
        self.assertFalse(self.out.exists())
        self.assertFalse(list(self.root.glob(".catalog-*")))


if __name__ == "__main__":
    unittest.main()
