# EmbyCache

**Your player. Your choice. Smarter buffering.**

[简体中文](README.zh-CN.md) · [Download](https://github.com/woosphinx/EBCache/releases/latest) · [Changelog](CHANGELOG.md) · [License](LICENSE)

EmbyCache is a lightweight, standalone read-ahead caching proxy for Emby. It helps reduce playback interruptions caused by network fluctuations, temporary slowdowns, and short connection outages.

Instead of relying on your player's built-in buffer, EmbyCache adds an independent caching layer between your Emby server and your player. Choose the interface, search experience, and playback features you prefer, without having to choose a player solely for its caching capabilities.

No player source-code changes are required. Connect a compatible Emby player through EmbyCache and sign in with your existing credentials.

## Features

- **Active read-ahead:** Fetch upcoming media bytes before the player requests them.
- **Configurable rolling cache:** Reuse a bounded sliding window during playback rather than retain complete movies.
- **Memory or hybrid storage:** Use RAM or a combination of memory and private temporary files.
- **Streaming resilience:** Continue serving available cached data during brief interruptions.
- **Automatic recovery:** Detect stalled upstream connections and resume from the last valid cached byte.
- **Player independence:** Keep your preferred compatible Emby client and its familiar interface.
- **Android TV support:** Keep the proxy running in the background via an Android foreground service, with optional startup on boot.
- **Local operation:** No required cloud service, account system, or analytics SDK; Android settings do not save your Emby password.

## How it works

```mermaid
flowchart LR
    A["Emby server"] --> B["EmbyCache"]
    B <--> C["Rolling cache"]
    B --> D["Your media player"]
```

EmbyCache forwards Emby API requests and prefetches supported media streams into a local sliding cache. If the upstream connection stalls, the player can continue reading available cached data while the proxy reconnects. Caching does not create bandwidth; sustained throughput below the media bitrate will eventually exhaust the buffer.

## Getting started

### Android TV

1. Download the [latest APK](https://github.com/woosphinx/EBCache/releases/latest) and install it on your TV or compatible Android TV box.
2. Open the app and enter your Emby server URL, including its port if needed (or your EmbyBond endpoint).
3. Choose a cache size and mode. **512 MiB hybrid** is the default.
4. Save the settings and start the service. Enable automatic startup if desired.
5. On the same device, configure your Emby player to use `http://127.0.0.1:18096` (or your configured port) and sign in with your usual Emby credentials.

The app and APK in the current release are still named EBCache / EmbyBond Cache. The Android interface is currently in Chinese. The current APK is debug-signed; a matching signing certificate is needed for an in-place update.

### Desktop / command line

Build from source with Go 1.23 or newer:

```bash
go build -o ebcache ./cmd/ebcache
./ebcache -upstream http://emby.example.com:8096 -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

On Windows, use `go build -o ebcache.exe ./cmd/ebcache` and run `.\ebcache.exe` with the same flags. Replace the example upstream with your actual server URL, or use [config.example.json](config.example.json). By default, the proxy listens on loopback for a player on the same device.

## Better together with EmbyBond

EmbyCache is fully independent of [EmbyBond](https://github.com/woosphinx/EmbyBond). To use them together, simply set the EmbyBond service URL as EmbyCache's upstream.

- **EmbyBond** aggregates available bandwidth across network paths.
- **EmbyCache** buffers ahead to improve playback resilience.

No special control protocol or changes to EmbyBond are required. Cache-aware bandwidth coordination is not implemented in the current version.

## Compatibility and limitations

- Active caching requires supported media with stable HTTP byte-range responses. HLS, DASH, live streams, subtitles, and unsupported or conditional range requests are passed through without active caching.
- The cache has a per-window capacity limit and the default is one active media session. Temporary files may briefly overlap during session replacement; a strict app-wide disk quota is not yet implemented.
- Automatic startup and background survival depend on the device's Android firmware and restrictions.
- The current release is **v0.3.0**. Linux race checks passed; initial TV installation and playback were reported successful by the maintainer. Broader device and outage validation is still pending.
- EmbyCache is not an offline downloader: it offers no permanent-download or media-export functionality. Use it only where your media provider allows playback caching.

## Documentation

- [Android TV installation and build guide (中文)](android/README.md)
- [Configuration, architecture and status API (中文)](docs/technical.md)
- [All version changes and validation history](CHANGELOG.md)

## Project philosophy

Buffering should not dictate which media player you use. EmbyCache focuses on doing one thing well: making streaming more resilient.

**Choose the player you love. Leave the buffering to EmbyCache.**

## License

[MIT](LICENSE). EmbyCache is an independent community project, not affiliated with or endorsed by Emby.
