# Mobile device lifecycle

Call `mobile_device` with an exclusive `session_id` and `action=capabilities`.
The returned actions describe the driver and build. They do not certify a device.
There is no iOS reset provider yet. Unsupported operations fail without attempting
a fallback. No operation performs a factory reset.

## Android management preview

Use a dedicated single-user Android 9+ device on USB ADB, with a working
operator recovery procedure. Do not enable this preview for shared production
devices until the reset and data-retention tests pass on that model.
Ordinary builds omit the helper. Management is an operator function. Restrict
access to Mobile accordingly. Projects with limited device grants cannot prepare
or release devices. Existing baselines from other projects block enrollment.

1. With JDK, aapt, zipalign and apksigner on PATH, set ANDROID_JAR to API 35 android.jar,
   D8_JAR to build-tools/lib/d8.jar and MOBILE_KEYSTORE to the operator's stable
   private keystore path outside source control. For Debian aapt use FRAMEWORK_RES
   pointing to the matching framework-res.apk. Run `sh android-helper/build.sh`
   and build the local app or remote runner with `go build -tags mobile_owner .`.
   Keep the same signing identity for updates. Never commit the keystore or
   distribute a build signed with a disposable test key.
2. On the runner, allow only reviewed package IDs in `clean_system_apps`
   (runner flag `-clean-system-apps`). Set a default browser and language.
   Use `prepare` with `confirm=true` on an account-free, credential-free phone.
   Pass an optional `clear_data` list of required system apps. This persists
   across sessions. An explicit empty list removes the requirement on prepare.
   Installation or update invalidates the old baseline. A pending enrollment
   must be completed or reviewed before the device can be used again.
3. Before production use, validate account removal and PIN reset on a dedicated
   test device with a disposable account. Verify both independently in Settings
   after reboot. Stop on failure. Repeat after OS, helper or firmware changes.
4. Restore the desired initial state and run `baseline_capture`. It must have
   no accounts or secure lock. Baseline responses contain only account types.
   Legacy stored account names are normalized on read. Recapture old baselines
   to replace those rows. Handle historical database backups separately.
5. Call `clean` with `confirm=true`. Managed cleanup clears every baseline
   third-party package and required system package. Additional `clear_data`
   targets must be baseline apps or allowlisted system apps. Keep privileged
   helper data separate. An optional policy example follows.

```json
{"action":"clean","session_id":"ses_…","confirm":true,"policy":{"reset_strategy":"selective","remove_accounts":true,"clear_screen_lock":true,"restore_settings":true,"require_verification":true,"reboot_after_clean":true}}
```

6. Require `clean=true` and run `verify_clean` in the same exclusive session
   before handing the device over. Reboot checks for a different boot ID,
   completed boot, unlocked user, accessible screen and managed helper readiness.
   Allow enough session TTL for the operation. Any error, missing result,
   discrepancy or unavailable runner should keep the device unavailable.
   Application clearing is verified by package-manager acknowledgments, not
   by inspecting private app data. Verification cannot detect subsequent
   in-app activity. Never reuse a previous result after user interaction.
7. For decommissioning only, `release` with `confirm=true` attempts to remove
   restrictions, the reset token, device ownership and helper. Inspect remaining
   policies. A manual reset may still be necessary.

This is selective cleanup. It cannot certify erasure of provider databases,
clipboard history, paired hardware, all files or inaccessible state. Test
account removal, app logins, photos, downloads, messages, contacts, clipboard,
keyboard history, VPN, network, language, default browser, admin privileges
and recovery from a lost ADB connection on each model. Do not assume a helper
can restore disabled debugging. Record elapsed reset time and repeat after
reboot. Devices without management retain the existing baseline comparison.
