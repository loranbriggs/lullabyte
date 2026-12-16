plugins {
    id("com.android.application")
}

android {
    namespace = "app.lullabyte"
    compileSdk = 36

    defaultConfig {
        applicationId = "app.lullabyte"
        minSdk = 26 // picture-in-picture, adaptive icons
        // Going to 37 needs the ACCESS_LOCAL_NETWORK runtime permission to reach the camera.
        targetSdk = 36
        versionCode = 1
        versionName = "1.0"
        ndk { abiFilters += listOf("arm64-v8a", "armeabi-v7a", "x86_64") }
    }
}

dependencies {
    // Prebuilt libwebrtc, the engine Chromium uses on the monitor Pi.
    implementation("io.github.webrtc-sdk:android:150.7871.10")
    testImplementation("junit:junit:4.13.2")
}
