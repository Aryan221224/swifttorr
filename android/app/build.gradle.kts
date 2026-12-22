import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// The native parts are put in src/main/jniLibs and src/main/assets by ../build.sh:
// the Go engine (libswifttorr.so), Python and ffmpeg for Android, and yt-dlp.

val keys = Properties().apply {
    val f = rootProject.file("keystore.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}

android {
    namespace = "app.swifttorr"
    compileSdk = 35

    defaultConfig {
        applicationId = "app.swifttorr"
        minSdk = 26
        // 34 on purpose: from 35 on Android ends a download service after 6 hours a day
        targetSdk = 34
        versionCode = 10701
        versionName = "1.7.1"
    }

    signingConfigs {
        if (keys.isNotEmpty()) create("release") {
            storeFile = file(keys.getProperty("storeFile"))
            storePassword = keys.getProperty("storePassword")
            keyAlias = keys.getProperty("keyAlias")
            keyPassword = keys.getProperty("keyPassword")
        }
    }

    buildTypes {
        // the same key, so a test build and a release can replace each other without losing data
        debug { signingConfigs.findByName("release")?.let { signingConfig = it } }
        release {
            isMinifyEnabled = false // the app's own code is small, and this way a release is exactly what was tested
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
        }
    }

    // one APK per processor type: each carries its own engine, player and video tools
    splits {
        abi {
            isEnable = true
            reset()
            include(*(project.findProperty("abis")?.toString() ?: "arm64-v8a,armeabi-v7a").split(",").toTypedArray())
            isUniversalApk = false
        }
    }

    packaging {
        jniLibs {
            // the video tools are programs: Android only runs them from the unpacked library folder
            useLegacyPackaging = true
            keepDebugSymbols += "**/*.so"
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
    androidResources { noCompress += "bin" }
    lint { abortOnError = true; checkReleaseBuilds = false }
}

dependencies {
    implementation("androidx.core:core-ktx:1.16.0")
    implementation("org.videolan.android:libvlc-all:3.6.5")
}
