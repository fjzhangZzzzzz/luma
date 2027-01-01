# Distribution inventory

Luma uses [Apache-2.0](../LICENSE). Third-party components retain their own
terms. The server ZIP includes the project license and the Go notices for its
target. The combined report below also covers the Android release classpath.

## Reproduce the combined report offline

Use the exact reviewed source revision, Go toolchain, populated module caches,
Python 3.10+, JDK 17, Android SDK 36 and a local Gradle 8.13 installation. Run from the
repository root with a new output filename.

    python -B scripts/notices.py THIRD-PARTY-NOTICES.txt --gradle /path/to/gradle-8.13/bin/gradle

On Windows pass the path to gradle.bat. The script runs Go with the local
toolchain, module proxy disabled and read-only module selection. Gradle runs
offline and resolves releaseRuntimeClasspath with generateReleaseLumaNotices.
APK builds use the same generator for the selected build type. Set LUMA_PYTHON
to the Python executable if python on Windows or python3 elsewhere is unavailable.
The Android-only generation path requires no Go installation.
Use trusted checkouts and caches. Gradle evaluates project build scripts.
Run twice with different output names and compare the files. Preserve the
reviewed output alongside the exact release it describes.

## Local inventory and limitations

* Server. The union of go list -deps for the five CGO-disabled release targets
  contains 11 external modules plus the Go runtime. These include modernc.org
  SQLite, libc, mathutil and memory, x/exp, x/sys, go-humanize, uuid, go-isatty,
  go-strftime and bigfft. The report includes matching root-level license,
  copyright, patent and notice files, including SQLITE-LICENSE and COPYRIGHT-MUSL.
  It does not inspect every nested package, generated source header or vendored
  component in the Go toolchain. Compare go version -m on unpacked release
  binaries with the union and review embedded third-party code separately.
* Source-only integrations. The 115 SDK v0.2.6 has an Apache 2.0 license in
  the local module cache. It is declared in go.mod and absent from the current
  cmd/luma release graph. Recheck its transitive dependencies if linked later.
  External Jellyfin and OpenList services and the optional host FFmpeg executable
  are outside the server ZIP. Inspect any future bundled binaries separately.
* Android. The local release configuration resolved 28 unique artifact
  coordinates, including eight Media3 1.8.0 modules, other AndroidX libraries,
  Kotlin stdlib 2.2.21, JetBrains annotations and Guava dependencies. The graph
  includes the empty listenablefuture conflict placeholder. BOMs and constraints
  without binaries are excluded, as are JUnit, Gradle plugins and debug samples.
  Compare the exact APK and its release sdkDependencies.txt with the selected
  artifacts. Coordinate counts can differ due to metadata-only components.
* Android evidence. Local POMs supplied Apache 2.0 declarations for 17
  coordinates. The remaining 11 were verified using the exact Google Maven
  and Maven Central POMs below. All 28 declare Apache 2.0 directly or by
  inheritance. The generator accepts only reviewed exact coordinates and
  includes the shared Apache 2.0 text. For a new version check the published
  artifact, parent POM and embedded notices before updating REVIEWED_APACHE
  in scripts/notices.py. It makes no online requests during generation.
  None of the 28 inspected runtime archives supplied matching embedded
  notice files. This does not establish whether additional upstream notices
  exist outside their AARs, JARs and nested JARs.

## Published declarations for local POM gaps

These links identify the reviewed artifacts and any license-bearing parent.
Recheck any version changes before adding them to the offline inventory.

* [androidx.annotation:annotation-jvm:1.6.0](https://dl.google.com/dl/android/maven2/androidx/annotation/annotation-jvm/1.6.0/annotation-jvm-1.6.0.pom)
* [androidx.arch.core:core-common:2.1.0](https://dl.google.com/dl/android/maven2/androidx/arch/core/core-common/2.1.0/core-common-2.1.0.pom)
* [androidx.arch.core:core-runtime:2.1.0](https://dl.google.com/dl/android/maven2/androidx/arch/core/core-runtime/2.1.0/core-runtime-2.1.0.pom)
* [androidx.concurrent:concurrent-futures:1.0.0](https://dl.google.com/dl/android/maven2/androidx/concurrent/concurrent-futures/1.0.0/concurrent-futures-1.0.0.pom)
* [androidx.customview:customview:1.0.0](https://dl.google.com/dl/android/maven2/androidx/customview/customview/1.0.0/customview-1.0.0.pom)
* [androidx.lifecycle:lifecycle-runtime:2.3.1](https://dl.google.com/dl/android/maven2/androidx/lifecycle/lifecycle-runtime/2.3.1/lifecycle-runtime-2.3.1.pom)
* [androidx.versionedparcelable:versionedparcelable:1.1.1](https://dl.google.com/dl/android/maven2/androidx/versionedparcelable/versionedparcelable/1.1.1/versionedparcelable-1.1.1.pom)
* [com.google.guava:failureaccess:1.0.2](https://repo.maven.apache.org/maven2/com/google/guava/failureaccess/1.0.2/failureaccess-1.0.2.pom) inherits [guava-parent 26.0-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/26.0-android/guava-parent-26.0-android.pom).
* [com.google.guava:guava:33.3.1-android](https://repo.maven.apache.org/maven2/com/google/guava/guava/33.3.1-android/guava-33.3.1-android.pom) inherits [guava-parent 33.3.1-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/33.3.1-android/guava-parent-33.3.1-android.pom).
* [com.google.guava:listenablefuture:9999.0-empty-to-avoid-conflict-with-guava](https://repo.maven.apache.org/maven2/com/google/guava/listenablefuture/9999.0-empty-to-avoid-conflict-with-guava/listenablefuture-9999.0-empty-to-avoid-conflict-with-guava.pom) inherits [guava-parent 26.0-android](https://repo.maven.apache.org/maven2/com/google/guava/guava-parent/26.0-android/guava-parent-26.0-android.pom).
* [org.jetbrains:annotations:13.0](https://repo.maven.apache.org/maven2/org/jetbrains/annotations/13.0/annotations-13.0.pom)

## Distribution checks

1. Review the exact binaries, adapted upstream code, assets and generated
   sources for additional copyright statements, modification notices and
   source materials. The script inventories license declarations and selected
   text files. It does not establish completeness of legal obligations.
2. Confirm each server ZIP has the executable, LICENSE and
   THIRD-PARTY-NOTICES.txt. The recovery drill verifies their presence and
   checks the manifest before executing the native binary.
3. Build the APK with Gradle 8.13 and inspect assets/LICENSE and
   assets/THIRD-PARTY-NOTICES.txt inside the ZIP. Confirm the license matches
   the root file and that the report lists each resolved runtime coordinate.
   The temporary artifact manifest containing local paths stays out of assets.
4. Verify container contents separately. The APK generator does not alter
   containers, sign packages or publish them.
