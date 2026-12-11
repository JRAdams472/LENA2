# Mobile Production Runbook

Operator runbook for taking the Lena companion app (`clients/mobile`) to
production against `https://api.lenaskitchen.app`. Each step is marked
**[repo]** (already done in the repository), **[operator]** (console or
machine step only the owner can perform), or **[verify]** (device
verification).

Related: `docs/store-checklist.md` covers the store-submission pre-flight
list; this runbook covers the release *configuration* track — signing,
OAuth trust, Firebase, and the on-device verification pass.

## 1. Release configuration — [repo] done

Release dart-defines live in `clients/mobile/config/release.json`
(gitignored; copy `config/release.json.example`). The production values:

```json
{
  "LENA_API_URL": "https://api.lenaskitchen.app/graphql",
  "LENA_GOOGLE_SERVER_CLIENT_ID": "865434629089-gg6p223alt8qqtjvgbr5hpqbeh414l4c.apps.googleusercontent.com",
  "LENA_GOOGLE_IOS_CLIENT_ID": "",
  "LENA_DISCORD_CLIENT_ID": "",
  "LENA_FACEBOOK_CLIENT_ID": "",
  "LENA_MICROSOFT_CLIENT_ID": "",
  "LENA_MICROSOFT_TENANT": "consumers",
  "LENA_LOCAL_MODEL_URL": "",
  "LENA_LOCAL_MODEL_TOKEN": "",
  "LENA_LOCAL_MODEL_ID": ""
}
```

Notes on each value:

- `LENA_API_URL` — production GraphQL endpoint. Verified live: the host
  answers with correct security headers through the double-proxy path.
- `LENA_GOOGLE_SERVER_CLIENT_ID` — the **Web** OAuth client ID the API
  already trusts as its JWT audience. Not a secret: it is embedded in the
  production web bundle as `NEXT_PUBLIC_GOOGLE_CLIENT_ID`. The mobile app
  exchanges a Google ID token whose `aud` must match this value exactly.
- `LENA_GOOGLE_IOS_CLIENT_ID` — only needed for iOS builds; blank on
  Android. See §6 for the iOS exclusion.
- Discord/Facebook/Microsoft — blank hides those login buttons entirely
  (LEN-154 P0). Safe to ship blank; fill in only if those providers are
  wanted on mobile.
- `LENA_LOCAL_MODEL_*` — see §5 Gemma distribution.

## 2. Android upload keystore — [operator]

The upload key is never committed. Generate it once and back it up
securely — losing it after Play enrollment means resetting the key
through Play support.

```powershell
keytool -genkey -v -keystore "$env:USERPROFILE\lena-upload.jks" `
  -keyalg RSA -keysize 2048 -validity 10950 -alias lena-upload
```

Choose strong passwords when prompted; they never enter chat or the repo.
Then create `clients/mobile/android/key.properties` (gitignored):

```properties
storeFile=C:/Users/<you>/lena-upload.jks
storePassword=<store password>
keyAlias=lena-upload
keyPassword=<key password>
```

`android/app/build.gradle.kts` picks the file up automatically; without
it, release builds fall back to the debug signature.

Extract the SHA-1 for the Google Cloud step below:

```powershell
keytool -list -v -keystore "$env:USERPROFILE\lena-upload.jks" -alias lena-upload |
  Select-String SHA1
```

## 3. Google Cloud Console — [operator]

All steps happen in the same Google Cloud project that owns the existing
Web OAuth client (`865434629089-…`).

1. Go to **APIs & Services → Credentials → Create Credentials → OAuth
   client ID**.
2. Application type: **Android**.
3. Name: `LENA Android (release)`.
4. Package name: `app.lenaskitchen.lena`.
5. SHA-1 certificate fingerprint: the upload-key SHA-1 from §2.
6. Create. No further values are needed from this client — its existence
   is what lets the `google_sign_in` plugin complete on Android. The
   server keeps trusting the Web client ID.

Repeat with the **debug** SHA-1
(`keytool -list -v -keystore "$env:USERPROFILE\.android\debug.keystore" -alias androiddebugkey -storepass android -keypass android`)
in a second Android client if developers need sign-in on debug builds.

When the app is later enrolled in **Play App Signing**, add the
app-signing SHA-1 from the Play Console as a third Android client —
until then sideloaded builds are signed by the upload key directly.

## 4. Firebase / push — [operator]

Android push ships in v1 (the app requests `POST_NOTIFICATIONS` behind a
rationale sheet); iOS push does not. Without `google-services.json` the
app builds and runs fine — push simply never initializes
(`PushService` catches the initialization failure), so this step is
required for push to actually function but not for release correctness.

1. In the [Firebase console](https://console.firebase.google.com/), open
   or create the project — use the same Google Cloud project as §3 so
   the OAuth clients and Firebase app share one identity.
2. **Add app → Android**: package `app.lenaskitchen.lena`.
3. Download `google-services.json` into `clients/mobile/android/app/`
   (gitignored — never commit it).
4. Rebuild. `android/app/build.gradle.kts` applies the
   `com.google.gms.google-services` plugin automatically when the file
   exists.
5. Cloud Messaging requires no further console configuration for basic
   push; the server-side sender credentials are a deployment concern
   documented in `docs/deployment.md` when push ships server-side.

## 5. Gemma on-device model distribution — [operator decision]

The assistant's on-device model is Gemma 3 1B IT int4 (~550 MB,
LiteRT-LM format), downloaded at runtime — it is not bundled in the
binary. `litert-community` Hugging Face repos are **license-gated**: the
download needs an authenticated Hugging Face token. Options:

- **Compile a token in** (`LENA_LOCAL_MODEL_TOKEN`): simplest. A HF
  read token baked into a shipped binary is extractable by a determined
  user, but the token is read-only and revocable; risk is limited to
  someone downloading the gated model with your identity. Accept the
  Gemma license on the HF account first.
- **Self-host an ungated mirror** (`LENA_LOCAL_MODEL_URL`): the model
  artifact behind any plain HTTPS URL — even the LENA VPS. No token in
  the binary, full control over availability; costs ~550 MB of bandwidth
  per installing device.
- Blank both: the model install fails at runtime with a visible error;
  the rest of the app is unaffected. Acceptable fallback but fails the
  LEN-192 acceptance item, so pick one of the first two.

`LENA_LOCAL_MODEL_ID` stays blank unless the artifact changes — the
default `gemma3-1b-it-int4` matches the default URL.

## 6. Apple sign-in / iOS — documented exclusion

Native Apple sign-in verification requires a signed device build, which
requires macOS/Xcode. **No macOS machine is available**, so per LEN-192's
escape hatch the iOS track is explicitly excluded from this wave:

- Code and config are in place (entitlement, bundle identifier, server
  audience trust via `LENA_APPLE_BUNDLE_ID`) and CI compiles the iOS
  Runner on `macos-latest` — see LEN-151 for the full verification
  record.
- What is missing is the *interactive* verification of the native Apple
  sheet on a physical device, plus Google sign-in on iOS (needs the iOS
  OAuth client and `GoogleService-Info.plist`).
- A future path exists without buying a Mac: an ad-hoc or TestFlight
  build produced by CI using a signing certificate exported into GitHub
  secrets, installed on the owner's registered iPhone. File as a
  follow-up if iOS becomes a launch target.

Server-side prerequisite whenever iOS does ship — set on the VPS api
service:

```ini
LENA_APPLE_BUNDLE_ID=app.lenaskitchen.lena
```

Apple Developer console side: register the bundle ID
`app.lenaskitchen.lena` as an explicit App ID with the **Sign In with
Apple** capability. This is independent of the Services ID used for web
sign-in.

## 7. Building the artifacts — [repo] verified

Compile-verified 2026-12-11 on this repo state:

```bash
cd clients/mobile
flutter build appbundle --release --dart-define-from-file=config/release.json
# √ Built build/app/outputs/bundle/release/app-release.aab
```

- **AAB** is the Play submission artifact — never submit the APK.
- For device sideloading, build the APK instead:
  ```bash
  flutter build apk --release --dart-define-from-file=config/release.json
  # install: adb install build/app/outputs/flutter-apk/app-release.apk
  ```
- R8 minification is on for release; `app/proguard-rules.pro` carries
  the MediaPipe rules flutter_gemma needs. Verified: the minified build
  compiles.
- Expect a large artifact (~230 MB) — flutter_gemma ships native
  inference libraries for all ABIs. Play delivery uses per-ABI splits so
  end-user download size is far smaller; sideloaded APKs carry everything.

## 8. On-device verification checklist — [verify]

With the release APK installed on the Android phone (signed with the
upload key, after §3's console step):

1. **Sign in with Google** against production — the system account sheet
   appears, completes, lands in the app. (If the sheet never completes,
   the SHA-1/package pair in §3 doesn't match the signing key.)
2. **Core flows live**: pantry list loads, barcode scan screen opens the
   camera, meal plan week renders, a bottle search round-trips against
   production data.
3. **Session persistence**: kill the app, relaunch — still signed in
   (refresh rotation working); sign out — returns to login.
4. **Model install** (§5 must be configured): assistant → local model →
   install, watch progress reach 100%, send one on-device message, then
   delete the model and confirm the state resets.
5. **Push** (if §4 done): enable notifications after the rationale
   sheet; confirm the token registration reaches the server logs.
6. **Approval gate**: a fresh account hits the pending-approval screen —
   use the owner account for verification.

Record results on LEN-192; screenshots from the phone are ideal proof.

## 9. What remains a store-side decision

Store submission, store assets, content rating, and reviewer accounts
are covered by `docs/store-checklist.md` and stay an explicit operator
decision — nothing in this runbook commits to submission.
