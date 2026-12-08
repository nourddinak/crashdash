export interface PromptValues {
  siteUrl: string;
  appName: string;
  packageName: string;
  appId: string;
  ingestKey: string;
  uploadToken: string;
  retentionDays: number;
}

/** The ready-to-paste prompt for an AI coding agent working inside the Android project. */
export function agentPrompt(v: PromptValues): string {
  const ingestUrl = `${v.siteUrl}/api/ingest/acra`;
  const mappingUrl = `${v.siteUrl}/api/mapping`;
  return `You are working inside the Android project for "${v.appName}" (package ${v.packageName}).
Add crash reporting that sends reports to my self-hosted crash dashboard. Follow these steps in order, and tell me what you changed at the end.

Values to use (do not change them):
- Dashboard URL: ${v.siteUrl}
- Ingest endpoint: ${ingestUrl}
- App ID (HTTP Basic login): ${v.appId}
- Ingest key (HTTP Basic password): ${v.ingestKey}
- Mapping upload token: ${v.uploadToken}

The ingest key only allows sending crash reports, so it may live in the app's code/BuildConfig.
The mapping upload token is a secret: NEVER commit it. Put it in local.properties (git-ignored) as
  crash.uploadToken=${v.uploadToken}
or read it from the environment variable CRASH_UPLOAD_TOKEN (for CI).

1. ACRA
   - Look up the latest stable version of ch.acra:acra-http on Maven Central and add both
     ch.acra:acra-core and ch.acra:acra-http (same version) to the app module. Use the version catalog if the project has one.
   - Create (or reuse) the Application class and initialise ACRA in attachBaseContext() with:
       buildConfigClass = BuildConfig::class.java
       reportFormat = StringFormat.JSON
       sharedPreferencesName = "crash_reporting"     (same file as the switch in step 2)
       alsoReportToAndroidFramework = true           (chain to the previous uncaught-exception handler)
       httpSender {
         uri = "${ingestUrl}"
         basicAuthLogin = "${v.appId}"
         basicAuthPassword = "${v.ingestKey}"
         httpMethod = HttpSender.Method.POST
         compress = true
         connectionTimeout = 10_000
         socketTimeout = 20_000
       }
       reportContent = listOf(
         REPORT_ID, APP_VERSION_CODE, APP_VERSION_NAME, PACKAGE_NAME, ANDROID_VERSION,
         BRAND, PHONE_MODEL, PRODUCT, STACK_TRACE, STACK_TRACE_HASH, THREAD_DETAILS,
         USER_APP_START_DATE, USER_CRASH_DATE, CUSTOM_DATA, INSTALLATION_ID, IS_SILENT,
         AVAILABLE_MEM_SIZE, TOTAL_MEM_SIZE)
     Do NOT include LOGCAT, EVENTSLOG, RADIOLOG, DROPBOX, DEVICE_ID, USER_EMAIL, USER_COMMENT,
     SHARED_PREFERENCES, SETTINGS_*, DISPLAY, ENVIRONMENT, BUILD, DUMPSYS_MEMINFO or FILE/MEDIA fields.
   - ACRA stores reports on disk and retries unsent ones on the next app launch automatically; keep that behaviour (do not disable it).
   - ACRA sends from a separate ":acra" process. In Application.onCreate(), return early when
     ACRA.isACRASenderServiceProcess() is true, so the app's normal startup code doesn't run there.
   - If the project uses Java instead of Kotlin, use the equivalent CoreConfigurationBuilder / HttpSenderConfigurationBuilder API.

2. "Crash reports" switch
   - Add a "Crash reports" on/off switch to the app's existing settings screen (on by default), with a short
     explanation ("Sends anonymous crash details to the developer to help fix bugs").
   - Store it in its own SharedPreferences file "crash_reporting" under the key "acra.enable" (ACRA's own
     enable key, so ACRA honours it automatically). Read this preference first thing in attachBaseContext,
     before anything else that could crash.
   - When the user turns it off: call ACRA.errorReporter.setEnabled(false) and delete unsent reports
     (delete the contents of context.getDir("ACRA-unapproved", MODE_PRIVATE) and context.getDir("ACRA-approved", MODE_PRIVATE)).
     When turned on: ACRA.errorReporter.setEnabled(true).

3. Custom data (helps debugging) — add with ACRA.errorReporter.putCustomData(key, value) right after init:
   - one_ui: One UI version on Samsung devices (read Build.VERSION.SEM_PLATFORM_INT via reflection;
     One UI major = (value - 90000) / 10000, minor = (value % 10000) / 100, sent as "major.minor", e.g. 140000 -> "5.0", 130100 -> "4.1"); omit on other devices.
   - security_patch: Build.VERSION.SECURITY_PATCH
   - install_type: "fresh" if firstInstallTime == lastUpdateTime (PackageInfo), otherwise "update"
   - installer: the installer package name if available (e.g. com.android.vending)
   - foreground: "true"/"false" — whether the app was in the foreground at crash time (track with
     ProcessLifecycleOwner if androidx.lifecycle:lifecycle-process is already a dependency, otherwise a
     simple ActivityLifecycleCallbacks started-activity counter). Update the value when it changes.
   - Any other non-personal state that clearly helps (e.g. shizuku: "running"/"not_running"/"not_installed" if the app uses Shizuku,
     the current screen name if trivially available).
   NEVER send Wi-Fi names/SSIDs, MAC addresses, IP addresses, phone numbers, account names, passwords, emails,
   location, contacts, file names from user storage, or any user content.

4. Ask me: "Do you also want Firebase Crashlytics?" and wait for my answer. If I say no, skip to step 5. If yes:
   - Check the Firebase CLI is installed and logged in: run \`firebase login:list\`. If it is missing or not logged in,
     tell me how to fix it (npm install -g firebase-tools, then firebase login) and SKIP the rest of this step.
   - Find the Firebase project (\`firebase projects:list\`); if there is none for this app, ask me before creating one
     with \`firebase projects:create\`.
   - Register the Android app if it is not registered yet: \`firebase apps:create android ${v.packageName} --project <projectId>\`
     (check \`firebase apps:list android --project <projectId>\` first).
   - Download the config: \`firebase apps:sdkconfig android <appId> --project <projectId> -o app/google-services.json\`.
   - Add the com.google.gms.google-services and com.google.firebase.crashlytics Gradle plugins, but APPLY them only
     if app/google-services.json exists (so the project still builds without it). Add the Firebase BoM and
     com.google.firebase:firebase-crashlytics (latest stable versions).
   - Make the SAME "Crash reports" switch control Crashlytics: add
       <meta-data android:name="firebase_crashlytics_collection_enabled" android:value="false" />
     to the manifest, and at startup call FirebaseCrashlytics.getInstance().setCrashlyticsCollectionEnabled(<switch value>);
     update it when the switch changes (and call deleteUnsentReports() when turned off).
   - Make sure BOTH ACRA and Crashlytics receive crashes: ACRA (initialised in attachBaseContext) is installed
     before Crashlytics, and alsoReportToAndroidFramework = true makes ACRA pass each crash on to the previous
     handler. Verify the chain by reading the code paths, and don't install any other uncaught-exception handler that swallows crashes.
   - Nothing from Firebase is ever sent to my dashboard; the two are completely separate.
   - Ask me whether google-services.json should be committed (it's not secret, but some teams keep it out of git).

5. Mapping upload (readable stack traces)
   - Add a Gradle task "uploadReleaseMapping" in the app module that runs after the release build is minified
     (finalizedBy on the minifyReleaseWithR8 task, or wired via the variant API) and uploads
     app/build/outputs/mapping/release/mapping.txt:
       POST ${mappingUrl}?versionCode=<versionCode>&versionName=<versionName>
       HTTP Basic auth: login "${v.appId}", password = the upload token (from local.properties "crash.uploadToken" or env CRASH_UPLOAD_TOKEN)
       Content-Type: text/plain, body = the raw mapping file (optionally gzip it and add Content-Encoding: gzip)
     Expect HTTP 200. If the token is missing or the upload fails, print a clear warning but do NOT fail the build.
     Use plain JDK HttpURLConnection inside the task (no extra plugins), and keep it configuration-cache friendly.
   - Equivalent manual command, for the README of the project:
       curl -u "${v.appId}:$CRASH_UPLOAD_TOKEN" -H "Content-Type: text/plain" --data-binary @app/build/outputs/mapping/release/mapping.txt "${mappingUrl}?versionCode=<versionCode>&versionName=<versionName>"

6. ProGuard/R8: make sure proguard-rules.pro contains
     -keepattributes SourceFile,LineNumberTable
   (and keep any existing rules). Don't add -renamesourcefileattribute unless it's already there.

7. Verify
   - Build the release variant (./gradlew assembleRelease, or bundleRelease if that is what the project uses) and fix any errors.
   - Send one test report:
     * If a device or emulator is available (adb devices), add a debug-only action (e.g. a hidden item in the
       debug build's settings) that calls ACRA.errorReporter.handleSilentException(RuntimeException("CrashDash test report")),
       install the debug build and trigger it.
     * Otherwise send a fake report directly:
       curl -u "${v.appId}:${v.ingestKey}" -H "Content-Type: application/json" --data '{"REPORT_ID":"test-'"$(date +%s)"'","PACKAGE_NAME":"${v.packageName}","APP_VERSION_CODE":1,"APP_VERSION_NAME":"test","ANDROID_VERSION":"14","BRAND":"test","PHONE_MODEL":"curl","STACK_TRACE":"java.lang.RuntimeException: CrashDash test report\\n\\tat ${v.packageName}.Test.run(Test.kt:1)","CUSTOM_DATA":{"source":"curl"}}' ${ingestUrl}
       (Expect HTTP 200.)
   - Then tell me to open ${v.siteUrl} and check the "${v.appName}" app for the test report.

8. Remind me to update the app's privacy policy: crash reports are sent to my own server (${v.siteUrl}) and to Google Firebase Crashlytics if it was added; list what is sent (app version, Android version, device brand/model, stack trace, a random installation ID, and the custom data keys above — no personal data), how long it's kept (${v.retentionDays} days), and that users can turn it off in Settings → "Crash reports".
`;
}
