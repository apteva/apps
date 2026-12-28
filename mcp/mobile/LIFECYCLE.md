# Mobile device lifecycle

Call `mobile_device` with an exclusive `session_id` and `action=capabilities`.
The returned actions describe the driver and build. They do not certify a device.
There is no iOS reset provider yet. Unsupported operations fail without attempting
a fallback. No operation performs a factory reset.

## Android management preview

Use a dedicated single-user Android 9+ device on USB ADB, with a working
operator recovery procedure. Do not enable this preview for shared production
devices until the reset and data-retention tests pass on that model.
Standard builds embed the signed helper. It is installed only by an explicit
prepare request. Management is an operator function. Restrict
access to Mobile accordingly. Projects with limited device grants cannot prepare
or release devices. Existing baselines from other projects block enrollment.

1. Upgrade both the app and remote runner to 0.17.2. Open a session and call
   `mobile_device` with `action=system_apps` before enrollment. This read-only
   operation requires Android ADB and works on an unmanaged phone.

   ```json
   {"action":"system_apps","session_id":"ses_…"}
   ```

   Each entry in `apps` has an `app_id`, detected `roles`, `allowlisted` and
   `required_on_clean`. The latter reflects the list selected during prepare.
   Mobile asks the primary user's package manager which built-in apps handle
   browser, calendar, contacts, files, gallery and messaging intents and lists
   keyboards. One app may have multiple roles. An empty roles list means no
   match. See `unavailable_roles` for queries the device could not answer.
   Discovery never changes configuration. Review each package before clearing
   it, especially system services and apps with separate data providers.
2. Allow only reviewed package IDs. The remote runner uses its own
   `-clean-system-apps` flag. The app setting `clean_system_apps` applies
   only to local devices. Set a default browser and language.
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
   targets must be baseline apps or allowlisted system apps. Mobile reads and
   restores settings after cleaning apps and files, then checks the result. Keep privileged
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

## Reboot

Upgrade the runner and app together. The runner handles reconnects. Call
`mobile_device` with `action=reboot` and the current `session_id`. The session
and video can pause while the phone restarts. Mobile checks for a new boot,
an unlocked phone, a ready helper on managed devices and an active session
before returning `ready=true`. You can immediately call `verify_clean`.
The four-minute limit covers the entire action, including cleanup when using
`reboot_after_clean`. An earlier caller deadline still applies.

- `device_locked` requires operator intervention. Do not retry automatically.
- `device_unavailable` with “did not reconnect after reboot” means Mobile could
  not confirm reconnection. Check connectivity and session status before a
  single retry. Wireless debugging can turn off on restart and require USB.
- `session_stopped` means stop or close interrupted the reboot. Do not retry.

Validate reboot over USB and each intended wireless connection on the target
model before relying on unattended resets.

## Maintaining the signed helper

The release includes `android-helper/owner.apk`. Normal Go builds embed it
without a special tag. The runner compares installed bytes with the bundled
APK before granting ownership and before each management command. A preview
APK signed with another key cannot be updated in place. Decommission such
devices with their original runner before switching signing identities.

Only rebuild the APK when its source changes. Keep the same signing identity
and increment the Android version code. Use JDK, aapt, zipalign and apksigner,
set ANDROID_JAR to API 35 android.jar, D8_JAR to build-tools/lib/d8.jar and
MOBILE_KEYSTORE to the protected release keystore outside Git. Debian aapt
may need FRAMEWORK_RES pointing to its matching framework-res.apk.
Run `sh android-helper/build.sh`. The script verifies the signer against
`android-helper/signer.sha256`. Review the APK and update the artifact digest
in TestStandardBuildOwner together. Never commit signing credentials.
