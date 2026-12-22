#!/bin/bash
# Builds the Android app. Needs: Go 1.26+, JDK 17+, Gradle 8.13+, the Android SDK (platform 35,
# build-tools 35) and NDK 28, with ANDROID_HOME set.
#   android/build.sh [abi…]        default: arm64-v8a armeabi-v7a
# The APKs land in android/app/build/outputs/apk/release. They are signed with the key named in
# android/keystore.properties (storeFile, storePassword, keyAlias, keyPassword); without that file
# with Android's debug key.
set -e
cd "$(dirname "$0")/.."
ABIS=("${@:-arm64-v8a}"); [ $# = 0 ] && ABIS=(arm64-v8a armeabi-v7a)
NDK=$(ls -d "$ANDROID_HOME"/ndk/*/toolchains/llvm/prebuilt/*/bin | tail -1)
YT=0.18.1; MVN=https://repo1.maven.org/maven2/io/github/junkfood02/youtubedl-android
SRC=android/app/src/main; DL=android/.deps; mkdir -p $DL $SRC/assets
for m in library ffmpeg; do [ -f $DL/$m.aar ] || curl -fL -o $DL/$m.aar $MVN/$m/$YT/$m-$YT.aar; done
[ -f $SRC/assets/yt-dlp.bin ] || curl -fL -o $SRC/assets/yt-dlp.bin https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp
for a in "${ABIS[@]}"; do
  case $a in
    arm64-v8a) export GOARCH=arm64; T=aarch64-linux-android26 ;;
    armeabi-v7a) export GOARCH=arm GOARM=7; T=armv7a-linux-androideabi26 ;;
    x86_64) export GOARCH=amd64; T=x86_64-linux-android26 ;;
    *) echo "unknown abi $a"; exit 1 ;;
  esac
  mkdir -p $SRC/jniLibs/$a
  CGO_ENABLED=1 GOOS=android CC=$NDK/$T-clang CXX=$NDK/$T-clang++ go build -trimpath -buildmode=c-shared -tags "nosqlite purego_utp" \
    -ldflags "-s -w -checklinkname=0 '-extldflags=-static-libstdc++ -Wl,-soname,libswifttorr.so,-z,max-page-size=16384'" -o $SRC/jniLibs/$a/libswifttorr.so .
  rm -f $SRC/jniLibs/$a/libswifttorr.h
  for m in library ffmpeg; do unzip -qoj $DL/$m.aar "jni/$a/libpython*" "jni/$a/libff*" -d $SRC/jniLibs/$a 2>/dev/null || true; done
done
cd android && gradle assembleRelease -Pabis="$(IFS=,; echo "${ABIS[*]}")"
ls -la app/build/outputs/apk/release/*.apk
