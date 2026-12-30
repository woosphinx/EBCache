# EmbyCache

**Your player. Your choice. Smarter buffering.**

[简体中文](README.zh-CN.md) · [Releases](https://github.com/woosphinx/EBCache/releases) · [Changelog](CHANGELOG.md)

EmbyCache (EBCache) is a lightweight, standalone read-ahead caching proxy for Emby. It helps keep playback going through network fluctuations, temporary slowdowns and short connection outages.

Instead of choosing a media player for its buffering capabilities, keep the one you like. Connect it through EmbyCache and sign in with your existing Emby credentials. No player source-code changes are required.

## Features

- **Active read-ahead:** Fetch upcoming media bytes before the player requests them.
- **Rolling cache:** Reuse a bounded sliding window instead of retaining complete movies.
- **Global fixed-size cache pool:** Concurrent sessions share a fixed global capacity and temporary-file budget; switching sessions releases old windows before creating new ones.
- **Flexible storage:** Choose memory-only caching or hybrid caching with private temporary files and a hot memory cache.
- **Automatic recovery:** A no-data watchdog detects stalled upstream reads and resumes from the last valid cached byte; cached data remains available during brief outages.
- **Playback awareness:** Small probe requests do not reset the main playback window; seeking outside the cached range creates a new window.
- **Accurate cache status:** Reports contiguous forward cache, distinct playback/cache states, starvation episodes and reconnect counters.
- **Optional EmbyBond co-scheduling:** Cache Feedback Protocol v1 lets a paired Android TV app send cache-watermark feedback to EmbyBond. Pairing tokens are stored with Android Keystore AES-256-GCM; feedback is disabled by default and standalone caching works without it.
- **Android TV background service:** Remote-friendly Chinese interface, optional startup on boot, foreground service operation and a diagnostics screen.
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

1. Download an APK from [Releases](https://github.com/woosphinx/EBCache/releases) or build the current debug APK using the [Android guide](android/README.md), and install it on a compatible Android TV device (Android 7.0 / API 24 or later).
2. Enter your Emby server URL, or the EmbyBond endpoint on your router.
3. Choose cache capacity and storage mode (default: **512 MiB hybrid**).
4. Save and start the service; enable startup on boot if desired.
5. On the same device, set your player's server address to `http://127.0.0.1:18096` (or your configured port) and sign in.
6. Optional: enable EmbyBond co-scheduling in Settings, enter the pairing address and pairing code, then pair. Use a trusted LAN only.

### Computer / command line

Build the Go core with Go 1.23 or later:

```sh
go build -o ebcache ./cmd/ebcache
./ebcache -upstream https://emby.example.com -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

On Windows, build `ebcache.exe` and run it with the same flags, or use EmbyBond Desktop for a graphical interface. See [example configuration](config.example.json).

## Cache coordination and version status

- **Go core source:** 0.4.0 adds Cache Feedback Protocol v1 sender/pairing support, a global fixed-capacity cache pool, detailed cache states, starvation/reconnect statistics and diagnostics.
- **Android package:** 0.4.0 adds co-scheduling settings, pairing and Keystore-backed credential storage, the simplified playback-first home screen, cache diagnostics and TV remote input fixes. The debug APK is signed with the Android debug certificate; in-place updates require the same signing certificate.
- **Cross-device feedback:** EmbyBond 0.6.1 implements the receiver (`POST /__embybond/cache-pair/v1` and `POST /__embybond/cache-feedback/v1`). See [Cache Feedback Protocol v1](docs/feedback-protocol-v1.md). Normal streaming through EmbyBond works without feedback.
- Desktop uses the pinned core with additional desktop-specific patches, including a shared temporary-directory budget. These are not standalone Android features.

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
- Cache capacity applies to a bounded sliding window within the global cache pool. Temporary files are released when sessions stop or are replaced; interrupted cleanup may leave bounded residuals that are accounted for in the temporary-file budget.
- Optional cross-device feedback uses the EmbyBond pairing address and code over the configured LAN. Use HTTPS or a trusted LAN only; never expose the pairing or feedback endpoint to the public internet.
- Auto-start and background survival depend on Android firmware and restrictions. Broader device, outage and night-time testing remains pending.
- No permanent download or media export feature. Follow your provider's caching and playback rules.

## Documentation

- [Android TV installation and build guide (中文)](android/README.md)
- [Configuration, architecture and status API (中文)](docs/technical.md)
- [Cache Feedback Protocol v1 (中文)](docs/feedback-protocol-v1.md)
- [All version changes and validation history](CHANGELOG.md)

## License

[MIT](LICENSE). EmbyCache is an independent community project, not affiliated with or endorsed by Emby.
