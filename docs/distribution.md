# 分发清单

Luma 采用 [Apache-2.0](../LICENSE) 许可证。第三方组件各自适用原有条款。服务端 ZIP 包含项目许可证和目标平台所需的 Go 声明。下文的合并报告还覆盖 Android 发布版的运行时类路径。

## 离线复现合并报告

使用审阅时确定的源码版本和 Go 工具链，提前填充模块缓存，并准备 Python 3.10+、JDK 17、Android SDK 36 和本地安装的 Gradle 8.13。在仓库根目录运行以下命令，每次使用新的输出文件名。

    python -B scripts/notices.py THIRD-PARTY-NOTICES.txt --gradle /path/to/gradle-8.13/bin/gradle

在 Windows 上传入 `gradle.bat` 的路径。脚本使用本地 Go 工具链，禁用模块代理，并以只读方式选择模块版本。Gradle 离线运行，通过 `generateReleaseLumaNotices` 解析 `releaseRuntimeClasspath`。APK 构建按选定的构建类型调用同一生成器。如果 Windows 上没有 `python` 命令，或其他平台没有 `python3` 命令，请将 `LUMA_PYTHON` 设为 Python 可执行文件的路径。仅生成 Android 声明时无需安装 Go。

Gradle 会执行项目构建脚本，请只使用可信的源码和缓存。用不同的输出文件名运行两次并比较结果。将审阅后的报告与对应的发布版本一同保存。

## 本地清单及其局限

* **服务端**。对五个禁用 CGO 的发布目标分别运行 `go list -deps`，取并集后得到 Go 运行时和 11 个外部模块，包括 modernc.org 的 SQLite、libc、mathutil 和 memory，以及 x/exp、x/sys、go-humanize、uuid、go-isatty、go-strftime 和 bigfft。报告收录根目录中匹配的许可证、版权、专利及声明文件，包括 `SQLITE-LICENSE` 和 `COPYRIGHT-MUSL`。脚本没有逐一检查嵌套包、生成源码的文件头或 Go 工具链随附的第三方组件。请对解压后的发布程序运行 `go version -m`，将结果与并集比对，并单独审阅程序内嵌的第三方代码。
* **仅在源码中声明的集成**。本地模块缓存中的 115 SDK v0.2.6 附有 Apache 2.0 许可证。`go.mod` 声明了该 SDK，当前 `cmd/luma` 发布版的依赖图中没有它。以后若将其链接进程序，请重新核查传递依赖。服务端 ZIP 不包含外部 Jellyfin 和 OpenList 服务，也不包含主机上可选的 FFmpeg 可执行文件。将来若随包分发其他程序，须另行检查。
* **Android**。本地发布配置解析出 28 个唯一的构件坐标，包括 8 个 Media3 1.8.0 模块、其他 AndroidX 库、Kotlin 标准库 2.2.21、JetBrains 注解和 Guava 相关依赖。依赖图包含用于避免冲突的空占位构件 `listenablefuture`。清单排除了没有二进制文件的 BOM 和约束，以及 JUnit、Gradle 插件和调试示例。请将实际 APK 及其发布版的 `sdkDependencies.txt` 与所选构件逐项比对。仅含元数据的组件可能导致坐标数量不同。
* **Android 许可证依据**。本地 POM 提供了 17 个坐标的 Apache 2.0 声明。其余 11 个已通过下列 Google Maven 和 Maven Central 上对应版本的 POM 核实。全部 28 个坐标都直接声明或继承了 Apache 2.0。生成器仅接受审阅过的精确坐标，附上共用的 Apache 2.0 全文，生成期间不发起网络请求。引入新版本时，先检查已发布的构件、父 POM 和内嵌声明，再更新 `scripts/notices.py` 中的 `REVIEWED_APACHE`。检查过的 28 个运行时归档均未包含匹配的声明文件。上游仍可能在 AAR、JAR 和嵌套 JAR 之外提供其他声明。

## 补充本地 POM 缺失信息的公开声明

下列链接指向已审阅的构件及声明许可证的父 POM。若版本有变，请重新核查后再纳入离线清单。

* [androidx.annotation:annotation-jvm:1.6.0](https://dl.google.com/dl/android/maven2/androidx/annotation/annotation-jvm/1.6.0/annotation-jvm-1.6.0.pom)
* [androidx.arch.core:core-common:2.1.0](https://dl.google.com/dl/android/maven2/androidx/arch/core/core-common/2.1.0/core-common-2.1.0.pom)
* [androidx.arch.core:core-runtime:2.1.0](https://dl.google.com/dl/android/maven2/androidx/arch/core/core-runtime/2.1.0/core-runtime-2.1.0.pom)
* [androidx.concurrent:concurrent-futures:1.0.0](https://dl.google.com/dl/android/maven2/androidx/concurrent/concurrent-futures/1.0.0/concurrent-futures-1.0.0.pom)
* [androidx.customview:customview:1.0.0](https://dl.google.com/dl/android/maven2/androidx/customview/customview/1.0.0/customview-1.0.0.pom)
* [androidx.lifecycle:lifecycle-runtime:2.3.1](https://dl.google.com/dl/android/maven2/androidx/lifecycle/lifecycle-runtime/2.3.1/lifecycle-runtime-2.3.1.pom)
* [androidx.versionedparcelable:versionedparcelable:1.1.1](https://dl.google.com/dl/android/maven2/androidx/versionedparcelable/versionedparcelable/1.1.1/versionedparcelable-1.1.1.pom)
* [com.google.guava:failureaccess:1.0.2](https://repo.maven.apache.org/maven2/com/google/guava/failureaccess/1.0.2/failureaccess-1.0.2.pom) 继承自 [guava-parent 26.0-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/26.0-android/guava-parent-26.0-android.pom)。
* [com.google.guava:guava:33.3.1-android](https://repo.maven.apache.org/maven2/com/google/guava/guava/33.3.1-android/guava-33.3.1-android.pom) 继承自 [guava-parent 33.3.1-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/33.3.1-android/guava-parent-33.3.1-android.pom)。
* [com.google.guava:listenablefuture:9999.0-empty-to-avoid-conflict-with-guava](https://repo.maven.apache.org/maven2/com/google/guava/listenablefuture/9999.0-empty-to-avoid-conflict-with-guava/listenablefuture-9999.0-empty-to-avoid-conflict-with-guava.pom) 继承自 [guava-parent 26.0-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/26.0-android/guava-parent-26.0-android.pom)。
* [org.jetbrains:annotations:13.0](https://repo.maven.apache.org/maven2/org/jetbrains/annotations/13.0/annotations-13.0.pom)

## 分发前检查

1. 审阅实际分发的二进制文件、改编的上游代码、资源和生成源码，查找其他版权声明、修改说明和源码材料。脚本只汇总许可证声明和部分文本文件，无法确认是否已履行全部法律义务。
2. 确认每个服务端 ZIP 均含可执行文件、`LICENSE` 和 `THIRD-PARTY-NOTICES.txt`。恢复演练会在运行本机程序前确认这些文件齐全并校验清单。
3. 使用 Gradle 8.13 构建 APK，检查 ZIP 内的 `assets/LICENSE` 和 `assets/THIRD-PARTY-NOTICES.txt`。确认许可证与仓库根目录中的文件一致，报告列出了每个已解析的运行时坐标。包含本地路径的临时构件清单不得放入 `assets`。
4. 单独核查容器内容。APK 生成器不会修改容器、签名或发布软件包。
