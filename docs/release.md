# 服务端归档与离线恢复

使用支持 SQLite 的 Python 3.10+ 和兼容 `go.mod` 的 Go 工具链。从审阅过的源码构建，提前用 `go mod download` 填充模块缓存。构建时禁用模块下载和自动工具链选择。比较多次构建的结果时，请保持 Go 和 Python 工具链、源码、依赖版本和构建环境一致。

使用目标发布标签中的演练脚本。从 alpha.19 起，本机演练会把内嵌的 Jellyfin 导出工具解压到临时目录，确认无法覆盖已有副本，并从 SQLite 导出一部合成测试影片。仍可用较旧的归档作为升级基线。

从仓库根目录运行命令，每次构建都选择**全新的输出目录**。

    python scripts/release.py build cache/server-001
    python scripts/release.py drill cache/server-001

试点期间，`build` 和 `reproduce` 默认以 Linux amd64 和 Windows amd64 为目标。显式指定的 `--target` 参数会替换默认目标。全部平台通过人工检查后，可用以下命令打包。

    python scripts/release.py build cache/server-002 --target linux-amd64 --target windows-amd64 --target linux-arm64 --target darwin-amd64 --target darwin-arm64

每个 ZIP 都包含可执行文件、`LICENSE` 和 `THIRD-PARTY-NOTICES.txt`，各文件使用固定时间戳。构建时导入 `scripts/notices.py` 收集目标平台的 Go 声明，无需运行 Gradle。详见[分发清单](distribution.md)。

所有选定目标构建完成后才会写入 `SHA256SUMS`。请弃用不完整的输出。如果系统提供 `sha256sum`，在输出目录运行 `sha256sum -c SHA256SUMS` 校验全部归档。请另行确认清单来源可信。校验和只能检测损坏，无法验证发布者身份。切勿使用不可信的二进制文件演练。以上流程不会上传、签名或构建 APK 和容器镜像。

演练需要 Python，以及包含本机归档和清单的可信输出目录。候选版本须原生支持 `setup`、`backup` 和 `restore` 命令。首次设置和重放配置时都可在命令末尾添加 `-index-only`，建完索引即退出，不开启监听。

    luma setup /private/local.json -index-only
    luma -config /private/local.json -index-only

此选项仅对本次调用生效。演练使用临时合成媒体目录回答设置提示，检查生成的配置、Unix 上的私有访问权限，以及能否根据保存的设置重建索引。

演练调用解压后的程序执行备份和恢复，并独立核查 `SHA256SUMS` 条目、SQLite 完整性、文件 ID 稳定性、共享收藏、评分和续播位置。恢复完成后和重建索引后都必须确认设备访问授权、访客权限范围和访客播放记录已清空。原数据库和快照各自的字节内容必须保持不变。

候选程序还会备份一个独立的合成私密媒体库，在没有订阅源的情况下恢复，确认系统拒绝按家庭模式建索引，再以私密模式离线重建索引。候选元数据、演员偏好、想看、跳过和清除选择的记录，以及试看反馈都必须保留。即使在升级演练中，这项私密媒体库检查也只使用候选版本。各平台的程序须分别在对应操作系统上完成演练。

## 从旧版本升级

将旧版和候选版 ZIP 分别保存在可信的发布目录中，各自配备匹配的 `SHA256SUMS`。从仓库根目录运行以下命令。

    python scripts/release.py drill cache/server-002 --from-release cache/server-001

位置参数指定候选版本目录。两个本机 ZIP 都通过校验和、目录结构和署名声明检查后，演练才会运行程序。命令会拒绝内容相同的可执行文件，并按升级顺序打印两个程序的哈希值。请依据可信的发布记录选择版本，脚本不会从目录名推断先后顺序。

旧版程序只需支持最初的 `-index-only` 接口，用于创建合成媒体库。Python 直接向该测试库写入所有者反馈、设备记录和没有对应设备的访客记录。候选程序备份旧版结构的数据库，恢复到新目录，再对恢复副本分别运行带 `-index-only` 的 `setup` 和 `-config`。

演练检查旧版文件收藏能否初始化作品收藏，或已有的共享收藏能否独立于文件标记保留下来。候选版本的恢复命令负责清理配对信息。演练不覆盖在线身份验证、原地升级时自动撤权或仅在启动监听时执行的迁移。

## 各平台的原生 CI 检查

快速迭代期间，拉取请求和推送到 `main` 的提交都会触发合成数据检查。新提交会取消同一拉取请求中过时的运行任务。仅试点服务端时，在本地运行相关测试并使用 `--target linux-amd64` 构建。发布来自受测提交且已验证的 Linux 归档和校验和。Android 客户端代码和协议未变时，继续使用现有客户端。

手动运行 `Verify`，检查容器并在 Linux amd64 和 Windows amd64 上执行原生恢复检查。发布 Linux arm64 和两种 macOS 架构的归档前，请选择 `full` 选项覆盖这些平台。工作流在每个选定目标的原生主机上执行全新恢复，并使用 alpha.13 初始化的合成媒体库执行升级。

CI 固定了该版本校验和清单的 SHA-256 摘要。演练在执行程序前根据清单校验 ZIP。更换基线时，请审阅相应发布版本，同时更新 URL 和清单摘要。禁止隐式选用最新版。只有 Linux amd64 还会比较两次独立的全新构建。以上检查覆盖 CLI 和 SQLite，不测试播放或真实凭据。

## Linux 本机冒烟测试

在 Linux amd64 或 arm64 主机上，从仓库根目录运行以下命令。使用可信清单和匹配的本机 ZIP。第一条命令检查清单中列出的全部归档。如果只有本机 ZIP，单独运行第二条命令即可，它会先校验该 ZIP 再解压。

    (cd cache/server-001 && sha256sum -c SHA256SUMS)
    python3 scripts/release.py drill cache/server-001

所有调用均使用合成文件，在启动 HTTP 或电视端监听前退出。成功时会打印 `PASS linux-amd64` 或 `PASS linux-arm64`。临时文件系统须允许执行程序，使用 `noexec` 挂载会导致程序无法启动。

## 备份和恢复独立安装的实例

服务端程序内置这两条命令。使用可信的本地文件系统，在媒体目录树之外选择已有的私有父目录。每次都使用新的输出目录。严格限制父目录的访问权限，尤其要注意 Windows 的权限继承。请将示例路径替换为实际数据库和存储位置。

    luma backup -db "/private/state/library.sqlite" -out "/private/pre-upgrade"
    luma restore -from "/private/pre-upgrade" -out "/private/recovered"

备份以只读方式打开源数据库，使用 SQLite 的 `VACUUM INTO` 获取一致的已提交数据视图，其中包括 WAL 中已提交的事务。数据库繁忙可能导致备份延迟或失败。切换实例时，在最终快照前停止新写入。两条命令都不会启动监听或联系服务提供方，均拒绝已存在的目标路径和作为源文件的符号链接。操作中断后请更换输出名称。

将 `library.sqlite` 与 `SHA256SUMS` 一同保存。备份**未经加密**，包含私密历史、设备凭据摘要和访客数据，须限制访问。切勿直接用备份启动 Luma。`SHA256SUMS` 仅用于检测损坏。只从可信快照恢复。媒体、配置、TLS 材料和匹配的程序须另行保存。

恢复命令先对复制的字节计算哈希值，再打开数据库检查 SQLite 完整性，然后在同一事务中清空恢复副本的 `guest_state`、`device_scopes`、`linked_devices` 和 `paired_device`。旧版数据库中缺失的表会跳过。设备表名遵循 SQLite 不区分大小写的查找规则。如果同名对象是视图或虚拟表，或发现非预期的触发器，恢复命令会在清理前拒绝继续。检查失败时请保留原始快照。清理后还会确认没有残留的访问记录，并再次检查数据库完整性。所有者的收藏、评分、播放进度和设备 ID 计数器都会保留。

切换前停止旧进程。沿用原媒体根目录和相对路径以保留 ID。仅检查本地媒体时，可离线运行以下命令。

    luma -index-only -local "/original/videos" -db "/private/recovered/library.sqlite"

私密数据库须使用专用的私密根目录和私密模式。恢复后的数据库应与运行中的数据库、快照分开存放。离线建索引无需密码、TLS 密钥、订阅源或模型访问权限。

    luma -private-library -index-only -web-port 18198 -local "/original/.luma-private" -db "/private/recovered/library.sqlite"

保留原有的递归扫描设置。验证完成后，将本地配置或启动参数中的数据库路径改为恢复后的文件。核对媒体库、收藏、反馈和续播位置。重新配对设备，并明确重新授予访客权限。如需回退，将升级前的原始快照恢复到另一个新目录，并使用匹配的旧版程序。合成数据演练覆盖数据库恢复，真实身份验证、解码和外部存储仍须单独检查。
