plugins {
    id("com.android.application")
}
// AGP 9 compiles Kotlin natively (built-in Kotlin support); applying the
// org.jetbrains.kotlin.android plugin on top registers the `kotlin`
// extension twice and fails, so it is intentionally not applied.

android {
    namespace = "dev.tdvorak.herald.smsagent"
    compileSdk = 35

    defaultConfig {
        applicationId = "dev.tdvorak.herald.smsagent"
        minSdk = 26
        targetSdk = 35
        versionCode = 1
        versionName = "0.1.0"
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
}

// Deliberately no dependencies beyond the Kotlin standard library (added by
// the Kotlin plugin) and the Android framework itself: HTTP goes through
// HttpURLConnection and the UI is plain framework views, so there are no
// third-party licences to audit for this agent.
