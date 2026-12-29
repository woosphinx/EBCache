plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Build-time Git commit without needing git on PATH: read .git/HEAD and ref.
fun readGitCommit(): String {
    return try {
        val gitDir = rootProject.projectDir.parentFile.resolve(".git")
        val head = gitDir.resolve("HEAD").readText().trim()
        val full = if (head.startsWith("ref:")) {
            val ref = head.removePrefix("ref:").trim()
            val refFile = gitDir.resolve(ref)
            val packed = gitDir.resolve("packed-refs")
            when {
                refFile.exists() -> refFile.readText().trim()
                packed.exists() -> packed.readLines()
                    .firstOrNull { it.endsWith(" $ref") }?.substringBefore(" ") ?: ""
                else -> ""
            }
        } else head
        if (full.length >= 7) full.substring(0, 7) else "unknown"
    } catch (_: Throwable) {
        "unknown"
    }
}

android {
    namespace = "com.ebcache.tv"
    compileSdk = 35
    buildToolsVersion = "35.0.0"

    defaultConfig {
        applicationId = "com.ebcache.tv"
        minSdk = 24
        targetSdk = 35
        versionCode = 400
        versionName = "0.4.0"
        buildConfigField("String", "GIT_COMMIT", "\"${readGitCommit()}\"")
    }

    buildFeatures {
        buildConfig = true
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    packaging {
        jniLibs {
            useLegacyPackaging = false
        }
    }
}

dependencies {
    // Built from ../../mobile by android/bind via gomobile bind (not committed).
    implementation(files("libs/ebcache.aar"))
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20240303")
}