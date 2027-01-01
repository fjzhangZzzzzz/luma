# Local container trial

Use a trusted single-user host with Docker Compose v2 and Linux containers. This trial exposes the unauthenticated Web interface on host loopback. Other local processes and containers with access to the Compose network can reach it. Keep it off shared networks. Do not enable TV pairing or attach production credentials.

Choose an existing folder of synthetic or authorized test videos. The server scans its top level at startup. UID and GID 65532 need directory traversal and read access to the mounted files. Use a dedicated test folder if these permissions are missing. Stop any other local Luma process on port 18096 before starting.

From the repository root, set LUMA_MEDIA_DIR to an absolute host directory. For example, in PowerShell use `$env:LUMA_MEDIA_DIR = (Resolve-Path ./demo).Path` or in a POSIX shell use `export LUMA_MEDIA_DIR="$PWD/demo"`.

```sh
docker compose config --quiet
docker compose up --build -d
docker compose logs --tail=30 luma
```

Open http://127.0.0.1:18096 with that exact host and port. Play a browser-compatible MP4, seek, pause and favorite it. Run `docker compose restart luma`, reload, and check that the favorite and resume point remain. Test that the source files remain unchanged. A restart also rescans the folder. Stop the trial with `docker compose stop`.

The named state volume stores the SQLite database, including private feedback. Keep the same Compose project name to reuse it. If switching to an unrelated library, use a new project name with a new volume to avoid associating identically named files with prior progress. The container sees only the selected media directory at /media.

The image contains a static server and an empty state directory. The build uses an explicit source allowlist in .dockerignore. Update it when adding server files or embedded assets. The builder tag is not digest-pinned. This configuration is a local trial and still requires a real build and runtime verification before release.
