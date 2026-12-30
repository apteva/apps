#!/bin/sh
# Use Android SDK build tools on PATH and a private, stable operator signing key.
set -eu
cd "$(dirname "$0")"
: "${ANDROID_JAR:?set ANDROID_JAR to API 35 android.jar}"
: "${MOBILE_KEYSTORE:?set MOBILE_KEYSTORE to the path of the signing keystore}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
javac --release 8 -d "$tmp/tests" WifiRecovery.java tests/WifiRecoveryTest.java
java -cp "$tmp/tests" ai.apteva.deviceowner.WifiRecoveryTest
javac --release 8 -classpath "$ANDROID_JAR" -d "$tmp" Admin.java Control.java ConnectionPolicy.java WifiPolicy.java WifiRecovery.java
java -cp "${D8_JAR:?set D8_JAR to build-tools lib/d8.jar}" com.android.tools.r8.D8 --min-api 28 --lib "$ANDROID_JAR" --output "$tmp" "$tmp"/ai/apteva/deviceowner/*.class
aapt package -f -M AndroidManifest.xml -S res -I "${FRAMEWORK_RES:-$ANDROID_JAR}" -F "$tmp/base.apk"
(cd "$tmp"; aapt add base.apk classes.dex)
zipalign 4 "$tmp/base.apk" "$tmp/aligned.apk"
apksigner sign --ks "$MOBILE_KEYSTORE" --out "$tmp/owner.apk" "$tmp/aligned.apk"
apksigner verify --print-certs "$tmp/owner.apk" > "$tmp/cert"
grep -Fxq "Signer #1 certificate SHA-256 digest: $(cat signer.sha256)" "$tmp/cert" || {
    echo 'Unexpected Mobile signing identity. The bundled APK was not replaced.' >&2
    exit 1
}
zipalign -c 4 "$tmp/owner.apk"
cp "$tmp/owner.apk" owner.apk
