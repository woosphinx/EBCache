# EmbyCache

**Your player. Your choice. Smarter buffering.**

[简体中文](README.zh-CN.md) · [Releases](https://github.com/woosphinx/EBCache/releases) · [Changelog](CHANGELOG.md)

EmbyCache (EBCache) is a lightweight, standalone read-ahead caching proxy for Emby. It helps keep playback going through network fluctuations, temporary slowdowns and short connection outages.

Instead of choosing a media player for its buffering capabilities, keep the one you like. Connect it through EmbyCache and sign in with your existing Emby credentials. No player source-code changes are required.

## Features

- **Active read-ahead:** Fetch upcoming media bytes before the player requests them.
- **Rolling cache:** Reuse a bounded sliding window instead of retaining complete movies.
- **Flexible storage:** Choose memory-only caching or hybrid caching with private temporary files and a hot memory cache.
- **Automatic recovery:** A no-data watchdog detects stalled upstream reads and resumes from the last valid cached byte; cached data remains available during brief outages.
- **Playback awareness:** Small probe requests do not reset the main playback window; seeking outside the cached range creates a new window.
- **Android TV background service:** Remote-friendly Chinese interface, optional startup on boot, and foreground service operation.
- **Local operation:** No required cloud account or analytics SDK; Android settings do not save your Emby password.

## How it works

```mermaid
flowchart LR
    A["Emby server or EmbyBond"] --> B["EmbyCache"]
    B <--> C["Rolling cache"]
    B --> D["Emby player"]
```

The proxy forwards Emby API requests and reads eligible media ahead through a streaming range connection. Once the forward buffer reaches its high watermark, prefetch slows or pauses rather than downloading the entire movie. Cache cannot create bandwidth: sustained throughput below the media bitrate eventually exhausts it.

## Getting started

### Android TV

1. Download an APK from [Releases](https://github.com/woosphinx/EBCache/releases) and install it on your compatible Android TV device (Android 7.0 / API 24 or later).
2. Enter your Emby server URL, or the EmbyBond endpoint on your router.
3. Choose cache capacity and storage mode (default: **512 MiB hybrid**).
4. Save and start the service; enable startup on boot if desired.
5. On the same device, set your player's server address to `http://127.0.0.1:18096` (or your configured port) and sign in.

### Computer / command line

Build the Go core with Go 1.23 or later:

```sh
go build -o ebcache ./cmd/ebcache
./ebcache -upstream https://emby.example.com -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

On Windows, build `ebcache.exe` and run it with the same flags, or use EmbyBond Desktop for a graphical interface. See [example configuration](config.example.json).

## Cache coordination and version status

- **Go core source:** 0.3.2 adds local read-only cache feedback, media session identity, forward watermarks, starvation and reconnect counters, enabling compatible local EmbyBond builds to adjust bandwidth.
- **Android package:** v0.3.0 is the documented APK version; the 0.3.2 core update has not been packaged into it. The APK is debug-signed and still named EBCache / EmbyBond Cache; in-place updates require the same signing certificate.
- **Cross-device feedback:** EmbyBond 0.6.0 implements the [Cache Feedback Protocol v1 receiver](https://github.com/woosphinx/EmbyBond/blob/main/docs/cache-feedback-v1.md). The corresponding sender is not implemented in the current standalone EmbyCache source or Android package. Normal streaming through EmbyBond already works without feedback.
- Desktop uses the pinned 0.3.2 core with additional desktop-specific patches, including a shared temporary-directory budget. These are not standalone Android features.

## Choose the right tool

All three projects are independent tools focused on Emby playback. They do not replace your media player or provide a general-purpose VPN.

| Project | Best for |
| --- | --- |
| [EmbyBond](https://github.com/woosphinx/EmbyBond) | Multi-path streaming on an OpenWrt router |
| [EmbyCache (EBCache)](https://github.com/woosphinx/EBCache) | Independent read-ahead caching on Android TV or a computer |
| [EmbyBond Desktop](https://github.com/woosphinx/EmbyBond-Desktop) | Bandwidth aggregation and caching on Windows |

Each can be used without the others. For a home network, combine EmbyBond on the router with EmbyCache on your playback device. On Windows, Desktop manages both shared cores locally.

## Compatibility and limitations

- Active caching requires stable, valid HTTP byte-range media. Unsupported ranges, HLS, DASH, live streams, subtitles and other ineligible requests are forwarded without active caching.
- Cache capacity applies to a sliding window, with one active media session by default. Old and new temporary files may briefly overlap during session replacement; a strict application-wide disk quota is not yet implemented in standalone EmbyCache.
- Auto-start and background survival depend on Android firmware and restrictions. Prior TV installation and initial playback were reported successful; broader device, outage and night-time testing remains pending.
- No permanent download or media export feature. Follow your provider's caching and playback rules.

## Documentation

- [Android TV installation and build guide (中文)](android/README.md)
- [Configuration, architecture and status API (中文)](docs/technical.md)
- [All version changes and validation history](CHANGELOG.md)

## License

[MIT](LICENSE). EmbyCache is an independent community project, not affiliated with or endorsed by Emby.
