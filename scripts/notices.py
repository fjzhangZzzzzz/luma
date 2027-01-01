"""Generate attribution text offline from a release checkout and local caches."""
import argparse
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import zipfile

ROOT = Path(__file__).resolve().parents[1]

# Reviewed exact release coordinates. Never infer terms from a group prefix.
REVIEWED_APACHE = frozenset("""
androidx.annotation:annotation-experimental:1.3.1
androidx.annotation:annotation-jvm:1.6.0
androidx.arch.core:core-common:2.1.0
androidx.arch.core:core-runtime:2.1.0
androidx.collection:collection:1.2.0
androidx.concurrent:concurrent-futures:1.0.0
androidx.core:core-ktx:1.5.0
androidx.core:core:1.8.0
androidx.customview:customview-poolingcontainer:1.0.0
androidx.customview:customview:1.0.0
androidx.exifinterface:exifinterface:1.3.6
androidx.lifecycle:lifecycle-common:2.3.1
androidx.lifecycle:lifecycle-runtime:2.3.1
androidx.media3:media3-common:1.8.0
androidx.media3:media3-container:1.8.0
androidx.media3:media3-database:1.8.0
androidx.media3:media3-datasource:1.8.0
androidx.media3:media3-decoder:1.8.0
androidx.media3:media3-exoplayer:1.8.0
androidx.media3:media3-extractor:1.8.0
androidx.media3:media3-ui:1.8.0
androidx.recyclerview:recyclerview:1.3.0
androidx.versionedparcelable:versionedparcelable:1.1.1
com.google.guava:failureaccess:1.0.2
com.google.guava:guava:33.3.1-android
com.google.guava:listenablefuture:9999.0-empty-to-avoid-conflict-with-guava
org.jetbrains.kotlin:kotlin-stdlib:2.2.21
org.jetbrains:annotations:13.0
""".split())

NOTICE = re.compile(r"(?:^|[._-])(?:licen[sc]es?|copying|copyright|notice|patents)(?:$|[._-])", re.I)
def files_at(directory):
    return {p.name: p.read_text(encoding="utf8") for p in sorted(directory.iterdir())
            if p.is_file() and NOTICE.search(p.name)}


def server(targets):
    env = dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local", GOWORK="off", GOFLAGS="", CGO_ENABLED="0")

    def go(*args):
        return subprocess.check_output(["go", *args], env=env, cwd=ROOT, text=True).strip()

    goroot = Path(go("env", "GOROOT"))
    sources = {}
    fmt = "{{if .Module}}{{if not .Module.Main}}{{.Module.Path}}@{{.Module.Version}}|{{.Module.Dir}}{{end}}{{end}}"
    for target in targets:
        env["GOOS"], env["GOARCH"] = target.split("-")
        for line in go("list", "-mod=readonly", "-deps", "-f", fmt, "./cmd/luma").splitlines():
            if line:
                name, directory = line.split("|", 1)
                sources[name] = Path(directory)
    yield "Go " + go("env", "GOVERSION"), files_at(goroot)
    for name, directory in sorted(sources.items()):
        yield name, files_at(directory)


def embedded(archive, prefix=""):
    found = {}
    with zipfile.ZipFile(archive) as z:
        for name in sorted(z.namelist()):
            if name.endswith("/"):
                continue
            if NOTICE.search(name.rsplit("/", 1)[-1]) and not name.endswith(".class"):
                found[prefix + name] = z.read(name).decode("utf8")
            if not prefix and name.endswith(".jar"):
                found.update(embedded(io.BytesIO(z.read(name)), name + "/"))
    return found


def server_notices(targets):
    sections = ["LUMA SERVER THIRD-PARTY NOTICES"]
    for name, texts in server(targets):
        if not texts or not all(text.strip() for text in texts.values()):
            raise RuntimeError(f"Missing server notices for {name}")
        sections.append("--- " + name + " ---")
        for filename, text in texts.items():
            sections.extend([filename, text])
    return "\n\n".join(sections) + "\n"


def pom_url(name):
    group, artifact, version = name.split(":")
    host = ("https://dl.google.com/dl/android/maven2/" if group.startswith("androidx.")
            else "https://repo.maven.apache.org/maven2/")
    return host + group.replace(".", "/") + f"/{artifact}/{version}/{artifact}-{version}.pom"


def android_assets(out, manifest):
    groups = {}
    for row in json.loads(manifest.read_text(encoding="utf8")):
        groups.setdefault(row["id"], set()).add(Path(row["path"]))
    if not groups or groups.keys() - REVIEWED_APACHE:
        raise RuntimeError(f"Review Android coordinates: {sorted(groups.keys() - REVIEWED_APACHE)}")
    sections = ["LUMA ANDROID THIRD-PARTY NOTICES", "Apache License 2.0 text is in the adjacent LICENSE file."]
    for name, archives in sorted(groups.items()):
        sections.extend(["--- " + name + " ---", "Apache-2.0 " + pom_url(name)])
        if name.startswith("com.google.guava:"):
            parent = "33.3.1-android" if ":guava:" in name else "26.0-android"
            sections.append("Inherited from " + pom_url("com.google.guava:guava-parent:" + parent))
        for archive in sorted(archives):
            for filename, text in embedded(archive).items():
                sections.extend([archive.name + "/" + filename, text])
    out.mkdir(parents=True, exist_ok=True)
    (out / "LICENSE").write_bytes((ROOT / "LICENSE").read_bytes())
    (out / "THIRD-PARTY-NOTICES.txt").write_bytes(("\n\n".join(sections) + "\n").encode())


def generate(out, gradle):
    from release import TARGETS
    subprocess.run([gradle, "--offline", "-q", "-p", "android", "generateReleaseLumaNotices"],
                   cwd=ROOT, check=True, env=dict(os.environ, LUMA_PYTHON=sys.executable))
    assets = ROOT / "android/build/generated/lumaNotices/release"
    sections = [server_notices(TARGETS), (assets / "THIRD-PARTY-NOTICES.txt").read_text(encoding="utf8"),
                (assets / "LICENSE").read_text(encoding="utf8")]
    with out.open("x", encoding="utf8", newline="\n") as stream:
        stream.write("\n\n".join(sections) + "\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("out", type=Path)
    parser.add_argument("--gradle", default="gradle", help="Local Gradle 8.13 executable")
    parser.add_argument("--android-artifacts", type=Path, help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.android_artifacts:
        android_assets(args.out, args.android_artifacts)
    else:
        generate(args.out, args.gradle)
