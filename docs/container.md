# 在本机试用容器

请在可信的单用户主机上使用 Docker Compose v2 和 Linux 容器。试用配置将无需身份验证的 Web 界面绑定到主机回环地址。本机其他进程和能访问 Compose 网络的容器也能连接该界面。请勿将其暴露到共享网络，也不要启用电视配对或配置生产凭据。

选择一个已有目录，存放合成视频或获准用于测试的视频。服务端启动时只扫描该目录的第一层。请确保容器进程（UID 和 GID 均为 65532）能遍历目录并读取挂载的文件。若权限不足，请使用专门的测试目录。启动前先停止占用本机 18096 端口的其他 Luma 进程。

在仓库根目录将 `LUMA_MEDIA_DIR` 设为主机上的绝对目录路径。例如，在 PowerShell 中运行 `$env:LUMA_MEDIA_DIR = (Resolve-Path ./demo).Path`，在 POSIX shell 中运行 `export LUMA_MEDIA_DIR="$PWD/demo"`。

```sh
docker compose config --quiet
docker compose up --build -d
docker compose logs --tail=30 luma
```

打开 http://127.0.0.1:18096，保持主机地址和端口不变。播放一个浏览器支持的 MP4 文件，跳转播放位置、暂停并收藏。运行 `docker compose restart luma` 后刷新页面，确认收藏和续播位置仍在，并检查源文件是否保持原样。重启时服务端会重新扫描目录。试用结束后运行 `docker compose stop`。

SQLite 数据库保存在具名状态卷中，其中包含私密反馈。沿用同一个 Compose 项目名即可复用该卷。切换到无关的媒体库时，请使用新的项目名和卷，避免把旧的播放进度关联到同名文件。容器只能通过 `/media` 访问选定的媒体目录。

镜像包含静态链接的服务端程序和一个空的状态目录。构建时使用 `.dockerignore` 中明确列出的源文件白名单。新增服务端文件或嵌入资源时，请同步更新白名单。构建镜像标签尚未用摘要锁定。此配置仅供本机试用，发布前仍需实际构建并验证运行情况。
