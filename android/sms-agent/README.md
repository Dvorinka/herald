# herald SMS agent (Android)

The device-side half of herald's SMS channel. It long-polls herald's
`/v1/sms-gateway/*` endpoints with a per-device Bearer token, sends each job
with the phone's default SMS subscription (`SmsManager`, long bodies split
with `divideMessage`), and reports `sent`/`failed` back. While the service
runs it also listens for incoming SMS (`SMS_RECEIVED_ACTION`, registered by
the service at runtime) and reports each arriving text to
`POST /v1/sms-gateway/inbound` — multipart bodies are joined, the receiving
subscription identifier rides along as `to_number` when available, and the
PDU timestamp is the provider message id. herald applies the keyword rules
server-side (a STOP reply suppresses the sender). A foreground service
keeps the poll alive; a boot receiver restarts it after a reboot if polling
was started.

Plain Android framework + Kotlin standard library only — HTTP is
`HttpURLConnection`, the UI is framework views. No third-party dependencies.

## Build

Prerequisites: JDK 17+ and an Android SDK (platform 35).

The Gradle wrapper resolves the SDK from, in order:

1. `local.properties` (`sdk.dir=...`) in this directory — never committed;
2. the `ANDROID_HOME` / `ANDROID_SDK_ROOT` environment variables.

On the maintainer's machine the SDK lives at `~/Android/Sdk`:

```sh
printf 'sdk.dir=%s/Android/Sdk\n' "$HOME" > local.properties
JAVA_HOME=/usr/lib/jvm/java-21-openjdk-amd64 ./gradlew assembleDebug
```

`gradle` does not need to be on `PATH`; the wrapper (`gradle-9.3.1`) is
committed, `gradle-wrapper.jar` included. The debug APK lands at
`app/build/outputs/apk/debug/app-debug.apk` (build output is gitignored and
never committed).

## Install (sideload)

1. Copy the APK to the phone (USB, `adb install app-debug.apk`, or any file
   transfer) and open it; allow "install from this source" when Android asks.
   It is a debug-signed build for your own devices — do not publish it.
2. Open the app, paste the **server URL** (your herald origin, e.g.
   `https://herald.example.com` — plain `http://` works for LAN testing) and
   the **device token** from herald, then press **Start polling** and grant
   the SMS and notification permissions.
3. The status line shows the last poll, job and heartbeat. In herald
   (SMS → Senders) the device row turns *Online* within a minute.

## Enrolment (matching the herald dashboard)

1. In herald: **SMS → Senders → Add sender → Android device**, give it a
   name. herald shows the device token **once** — copy it then; it cannot be
   shown again (rotating the token is the recovery path).
2. Install this app on the phone and paste the server URL and token.
3. Press Start, grant permissions. Send a test SMS from herald to a number
   you control; it should arrive from this phone's number and show as *Sent*.

## Battery optimisation

Polling needs the app to survive doze and OEM battery killers:

- Android Settings → Apps → herald SMS agent → Battery →
  **Unrestricted** (exempt from battery optimisation).
- On Xiaomi/Redmi (MIUI), Samsung, Oppo and similar, also allow
  "autostart"/"run in background" for the app. See
  <https://dontkillmyapp.com> for the per-maker steps.
- The persistent notification is required by Android for a foreground
  service; it is how you can tell polling is still alive.

## Known limitations (v1)

- **No delivery reports**: the agent reports when the radio accepted the
  message, not when the recipient's handset confirmed it.
- **Inbound only while polling**: incoming texts are reported only while
  the foreground service runs (press Start). The agent needs
  `RECEIVE_SMS` for this; it never requests `READ_SMS`, so it cannot browse
  your message history — it only sees texts as they arrive. If an inbound
  report POST fails, the status line says so and the text is not retried.
- **Default SIM only**: on dual-SIM phones jobs go through the default SMS
  subscription. Per-SIM selection is not implemented.
- **OEM battery killers** can still stop the foreground service on aggressive
  builds; the dashboard shows the device going offline.
- The result of a job is reported once; if that final POST fails, the status
  line says so and the server's own retry policy decides what happens next.
