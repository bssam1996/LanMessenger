buildscript {
    dependencies { classpath("org.jetbrains.kotlin:kotlin-gradle-plugin:2.3.20") }
}

plugins {
    id("com.android.application") version "9.3.1"
}

android {
    namespace = "app.lanmessenger"
    compileSdk = 37
    ndkVersion = "28.2.13676358"
    defaultConfig {
        applicationId = "app.lanmessenger"
        minSdk = 29
        targetSdk = 37
        val release = providers.gradleProperty("releaseVersion").orNull
        versionName = release ?: "1.0"
        versionCode = if (release == null) 1 else {
            // Reserve three digits each for minor and patch, within Android's versionCode limit.
            require(Regex("""(0|[1-9][0-9]{0,3})(\.(0|[1-9][0-9]{0,2})){2}""").matches(release)) {
                "Expected a release version like 1.2.3 (minor and patch up to 999)"
            }
            val (major, minor, patch) = release.split('.').map(String::toInt)
            require(major <= 2099) { "Major version must be at most 2099" }
            major * 1_000_000 + minor * 1_000 + patch + 1
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    sourceSets["main"].jniLibs.directories.add("build/native")
    sourceSets["main"].res.directories.add("build/icon")
    // Go already strips these libraries.
    packaging.jniLibs.keepDebugSymbols += "**/liblan.so"
}

val goRoot = projectDir.parentFile
val buildNative = tasks.register("buildNative") {
    inputs.files(fileTree(goRoot) { include("*.go", "*.c", "go.*", "web/**") })
    inputs.file(goRoot.resolve("winres/icon.png"))
    outputs.dirs(layout.buildDirectory.dir("native"), layout.buildDirectory.dir("icon"))
    val ndk = androidComponents.sdkComponents.ndkDirectory
    val output = layout.buildDirectory
    val runner = project.providers
    doLast {
        val host = System.getProperty("os.name")
        val platform = when {
            host.startsWith("Windows") -> "windows-x86_64"
            host.startsWith("Mac") -> "darwin-x86_64"
            else -> "linux-x86_64"
        }
        val clang = ndk.get().file("toolchains/llvm/prebuilt/$platform/bin/clang").asFile
        val icon = output.file("icon/drawable-nodpi/launcher.png").get().asFile
        icon.parentFile.mkdirs()
        goRoot.resolve("winres/icon.png").copyTo(icon, overwrite = true)
        for ((abi, arch, target) in listOf(
            Triple("arm64-v8a", "arm64", "aarch64"),
            Triple("x86_64", "amd64", "x86_64")
        )) {
            val lib = output.file("native/$abi/liblan.so").get().asFile
            lib.parentFile.mkdirs()
            val build = runner.exec {
                workingDir(goRoot)
                environment("GOOS", "android")
                environment("GOARCH", arch)
                environment("CGO_ENABLED", "1")
                environment("CC", "\"$clang\" --target=$target-linux-android29")
                commandLine("go", "build", "-trimpath", "-buildmode=c-shared", "-ldflags=-s -w", "-o", lib, ".")
                isIgnoreExitValue = true
            }
            check(build.result.get().exitValue == 0) { build.standardError.asText.get() }
            lib.resolveSibling("liblan.h").delete()
        }
    }
}
tasks.named("preBuild") { dependsOn(buildNative) }


