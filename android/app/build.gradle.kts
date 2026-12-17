import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Version wie beim Go-Programm: VERSION_NAME aus CI (Release-Tag), sonst "dev"
val versionNameProp = (project.findProperty("versionName") as String?) ?: "dev"
// versionCode muss bei jedem Update steigen: aus "1.2.3" wird 10203
val versionCodeProp = Regex("""^v?(\d+)\.(\d+)\.(\d+)""").find(versionNameProp)?.destructured
    ?.let { (a, b, c) -> a.toInt() * 10000 + b.toInt() * 100 + c.toInt() } ?: 1

// Signatur: android/keystore.properties (nicht im Repo) oder Umgebungsvariablen aus CI.
// Ohne Schlüssel wird mit dem Debug-Schlüssel signiert (Updates per Neuinstallation).
val ksProps = Properties().apply {
    val f = rootProject.file("keystore.properties")
    if (f.exists()) f.inputStream().use { load(it) }
}
fun ks(name: String, env: String): String? = ksProps.getProperty(name) ?: System.getenv(env)

android {
    namespace = "de.seniortv.firetv"
    compileSdk = 35

    defaultConfig {
        applicationId = "de.seniortv.firetv"
        minSdk = 21          // Fire TV Stick 1. Generation (Fire OS 5 = Android 5.1)
        targetSdk = 28       // ältere Regeln für Hintergrundstart (Autostart beim Einschalten)
        versionCode = versionCodeProp
        versionName = versionNameProp
        ndk {
            abiFilters += listOf("armeabi-v7a", "arm64-v8a")
            // nur zum Testen im Emulator: -PextraAbi=x86
            (project.findProperty("extraAbi") as String?)?.let { abiFilters += it }
        }
    }

    signingConfigs {
        val store = ks("storeFile", "SENIORTV_KEYSTORE")
        if (store != null && file(store).exists()) {
            create("release") {
                storeFile = file(store)
                storePassword = ks("storePassword", "SENIORTV_KEYSTORE_PASSWORD")
                keyAlias = ks("keyAlias", "SENIORTV_KEY_ALIAS") ?: "seniortv"
                keyPassword = ks("keyPassword", "SENIORTV_KEY_PASSWORD") ?: storePassword
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.findByName("release") ?: signingConfigs.getByName("debug")
        }
    }

    // Go-Controller als "Bibliothek", damit Android ihn ausführbar entpackt
    sourceSets["main"].jniLibs.srcDir("../../dist/android")
    sourceSets["main"].assets.srcDir("build/generated/channelAssets")

    packaging { jniLibs { useLegacyPackaging = true } }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    lint { abortOnError = false; checkReleaseBuilds = false }
}

kotlin {
    compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
}

// mitgelieferte Senderliste in die App
val copyChannels by tasks.registering(Copy::class) {
    from("../../channels/channels.json")
    into(layout.buildDirectory.dir("generated/channelAssets"))
}
tasks.named("preBuild") { dependsOn(copyChannels) }

dependencies {
    val media3 = "1.8.0" // letzte Version mit minSdk 21
    implementation("androidx.media3:media3-exoplayer:$media3")
    implementation("androidx.media3:media3-exoplayer-hls:$media3")
    implementation("com.google.zxing:core:3.5.3")
}
