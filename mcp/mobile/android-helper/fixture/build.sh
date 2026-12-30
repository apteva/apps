#!/bin/sh
# A permissionless, code-free package with a disposable signing identity.
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
aapt package -f -M AndroidManifest.xml -I "${FRAMEWORK_RES:-$ANDROID_JAR}" -F "$tmp/base.apk"
zipalign 4 "$tmp/base.apk" "$tmp/aligned.apk"
openssl rand -hex 32 > "$tmp/password"
keytool -genkeypair -alias fixture -keyalg RSA -keystore "$tmp/fixture.p12" -storepass:file "$tmp/password" -dname "CN=Mobile Test Fixture" -validity 3650
apksigner sign --ks "$tmp/fixture.p12" --ks-pass "file:$tmp/password" --out "$tmp/test.apk" "$tmp/aligned.apk"
apksigner verify "$tmp/test.apk"
cp "$tmp/test.apk" fixture.apk
