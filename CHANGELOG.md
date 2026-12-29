# Changelog / 更新日志

This file is the single canonical version history for EmbyCache (formerly documented as EBCache / EmbyBond Cache). 本文件统一维护所有版本的变更与验证记录；README 和安装指南不再重复记录各版本的变更。历史版本按原发布名称保留。

## Unreleased / 未发布

- Docs: adopt EmbyCache as the public-facing product name, introduce English and Simplified Chinese README files, and separate installation/technical documentation from version history. 文档品牌更新，不涉及程序内部名称、APK、仓库地址或版本号变更。

## v0.3.2 — 2026-12-29 (Go core source)

- Add loopback cache feedback, media identity, forward watermarks, starvation and reconnect counters. Android APK version unchanged.
- 同步缓存核心的预读、会话反馈与断流恢复改进，未更新电视安装包。

## v0.3.0 — 2026-12-28

稳定性整改：上游无数据看门狗、缓存生命周期与并发安全、主播放/探测/Seek 隔离、错误分类与实体校验、普通完整 GET 缓存兼容（源码、自动化测试与 debug APK 构建已完成；发布后实机反馈见下文）。

### 新增与整改

- **配置**
  - `prefetch.no_data_timeout_sec`（默认 `3`，校验范围 `1..120`），`config.example.json` 同步加入
- **上游无数据看门狗（`internal/session/prefetch.go`）**
  - 仅在 `OpenRange` 与 `Body.Read` 等待上游数据时启动计时器，每收到数据刷新；高水位 `waitWriteBudget` 暂停期间不误杀连接
  - 超时取消当前请求并从最后连续写入位置 `pos` 退避重连，不清空缓存、不重建 Session、不中断正在读取的缓存；请求结束取消并关闭 stream
- **缓存生命周期与并发安全（`internal/cache/cache.go`）**
  - `Window` 增加 `ioMu` 读写锁保护文件 I/O，读写期间固定块 pin；`Close` 先置关闭标记并唤醒等待者，再等待在途 I/O 结束，然后清理块、元数据并删除临时文件（锁顺序 `ioMu -> w.mu`）
  - 新增 `TryReadAt` 只读已缓存数据、不阻塞；`FileSize()` 返回创建时确定的文件逻辑大小
- **Session 主播放 / 探测 / Seek 区分（`internal/session/session.go`、`manager.go`）**
  - `Handle` 增加 `fullGET` 参数：无 Range 的普通完整 GET 进入缓存流程并返回 200，Range GET 返回 206
  - 小范围探测（非 `fullGET` 且 `rangeLen <= small_probe_kib`）仅在已缓存时用 `TryReadAt` 读取，不修改 `readOffset`、主令牌、generation 或预读；未缓存时透明透传
  - 每次主请求递增 `mainSeq` 并设置 `activeMain` 令牌，`onDelivered` 通过主令牌检查拒绝旧请求推进 `readOffset`；同 generation 内检查与驱逐之间仍有逻辑竞争风险，后续完善
  - 位于 `[cacheStart, fetchOffset]` 内的非探测请求复用当前窗口；范围外才 `resetLocked(start)` 并递增 generation
  - 预读和读取等待绑定 `genCtx`，`mergedReadContext` 使用 `context.AfterFunc` 合并请求与代次取消
  - `Manager.Create` 全程持 `m.mu` 执行查重、按 `MaxSessions` 淘汰、创建窗口与插入；被淘汰 Session 解锁后再 `Close()`，避免并发创建突破上限与持锁调用回调
- **错误分类与媒体实体校验（`internal/prefetch/source.go`）**
  - 新增 `StatusError`、`StatusCode`、`IsAuthStatus`、`IsMediaGoneStatus`、`IsRetryableStatus`
  - 401/403 标记认证异常、404/410 标记媒体地址失效并降级；429/5xx/网络错误保留指数退避（300ms 起步、翻倍、上限 2s）；非 206、Range 不支持、`Content-Range`/`Content-Length` 协议异常降级；本地 `WriteAt` 失败停止重试
  - 严格校验 `Content-Range` 起点/终点/total、`crEnd < crTotal`、有界请求终点与 `Content-Length`；新增 `boundedBody` 限制读取不超过声明范围
  - ETag/Last-Modified 或 total 变化判定实体变化并丢弃旧缓存
- **媒体 key 与认证指纹（`internal/proxy/media.go`）**
  - `sessionKey` 纳入所有非凭据 query 参数的 sha256 截断指纹（不存原文），区分不同媒体版本/转码参数
  - `authFingerprint` 覆盖 `X-Emby-Token`、`X-Emby-Authorization`、`Authorization`、`X-MediaBrowser-Token`、`Cookie` 及 query 凭据键（大小写不敏感）
- **状态机与状态展示（`internal/stats/stats.go`、`internal/session/manager.go`、`internal/proxy/server.go`）**
  - 状态快照新增 `cacheState`、`cacheStateReason`、`playbackUsingCache`、`mainPlaybackActive`、`upstreamReconnecting`、`authAbnormal`、`mediaAddressInvalid`
  - 新增 8 个缓存状态：`service_stopped`、`waiting_playback`、`building`、`accelerating`、`sufficient`、`upstream_error_using_cache`、`upstream_reconnecting`、`not_using_cache`
  - 新增 `NoteUnused(reason)` 与 `NoteProbeFailure(reason, auth, gone)`，对 HLS/DASH/字幕/直播/多 Range/`If-Range`/非法 Range/尾部小探测/缓存会话创建失败记录未使用缓存原因
- **Android TV 适配（v0.3.0，versionCode 300）**
  - `StatusData.kt` 解析全部 v0.3 状态字段；`MainActivity.kt` 显示中文缓存状态、当前播放是否使用缓存及原因、上游重连次数
  - `strings.xml` / `activity_main.xml` 调整“已使用缓存 / 总缓存容量”“连续有效前向缓存量”等文案并新增状态行
  - `StatusDataTest.kt` 更新状态 JSON 解析断言；`android/scripts/build.ps1` 输出名更新为 `EBCache-v0.3.0-*.apk`
- **测试**
  - 新增 `internal/proxy/stability_test.go` 6 项：看门狗静默停流取消恢复、小探测不干扰主播放、401/404 永久错误停止重试、重连与 Seek 字节一致、完整 GET 200 缓存、并发 Seek 与 generation 切换
  - `internal/cache/cache_test.go` 新增 `TestConcurrentReadWriteCloseSafety`（memory/hybrid 并发读写关闭）
  - `internal/config/config_test.go` 增加 `no_data_timeout_sec` 默认值与非法值断言

### 发布时验证（2026-12-28，本机 Windows，未实机）

- Go：`gofmt -l` 无输出；`go build ./...`、`go vet ./...` 通过；`go test ./... -short -count=1 -timeout=60s` 全部通过
- race：发布时本机缺少可用 Windows cgo C 编译器（NDK clang 亦缺少 `stdlib.h`），本机未完成；后续 Linux CI 检测结果见下文
- Android：`gomobile bind`（arm64 + armv7，API 24+）成功；JVM 单元测试 7 项全部通过；`lintDebug` 通过（0 error，38 warning）；`assembleDebug` 成功
- APK：`dist/EBCache-v0.3.0-debug.apk`，28,999,314 字节，SHA-256 `AAB488FB8634A92BFAA70E4A70186B0F75727261B9A7E68D948D91E4098CB83C`；`aapt dump badging` 为 `com.ebcache.tv` / versionName `0.3.0` / versionCode `300` / minSdk 24 / targetSdk 35；`apksigner verify` 通过（v2，Android Debug 证书）

### 发布后验证（2026-12-28）

- Linux GitHub Actions [Go race check](https://github.com/woosphinx/EBCache/actions/runs/52215583383) 成功，执行 `go test -race ./... -short -count=1 -timeout=180s`，主分支与 v0.3.0 核心源码一致。
- 维护者反馈：TCL 电视已安装并能够正常播放，白天试用中此前经常发生的卡顿未再出现。该反馈是初步实际使用记录，并非完整验证矩阵或夜间性能保证。

### 尚未完成

- TCL 电视完整验证：连续前向缓存增长、可控断流及恢复、Seek、退出后的资源回收、冷启动及待机唤醒；夜间高峰待观察。
- 正式发布签名（当前为 debug 签名 APK，仅用于实机验证）
- 可靠码率来源与缓存保护时间计算（当前仍返回 `null`）

## v0.2.0 — 2026-12-28

Android TV 客户端、gomobile 绑定与完整构建工具链（源码与 APK 构建已完成，待 TCL 实机验证）。

### 新增

- `android/` 独立 Android TV 工程（Kotlin 原生 View，minSdk 24，targetSdk 35，versionCode 200）：
  - `MainActivity`：极简中文状态页（服务状态、上游连接、上游地址、本地代理地址、缓存占用、下载速度、连续有效缓存量、预计缓存保护时间、启停、设置），每秒刷新
  - `SettingsActivity`：上游地址、监听端口、缓存容量（128/256/512/1024/2048 MiB）、缓存方式（hybrid/memory）、开机自动启动、服务启停、清理缓存、保存/返回
  - `EbCacheService`：`specialUse` 前台服务，持有 Go 代理生命周期；START_STICKY；退出界面后保持运行；停止时同步释放全部资源；启动失败中文提示并回收服务
  - `BootReceiver`：可选开机自启动；被系统限制时记录待启动标记，由主界面重试
  - 配置/缓存均位于应用私有空间；不保存 Emby 凭据；`allowBackup=false`
  - 遥控器焦点样式、中文界面、TV banner 与应用图标
- `android/bind/`：独立 gomobile 绑定 module，导出 `com.ebcache.ebcachetv.Ebcachetv`（`start/stop/statusJSON/defaultConfigJSON/version`），核心 `go.mod` 保持 Go 1.23 与零第三方依赖
- `android/scripts/build.ps1`：一键 gomobile bind（ARM64 + ARMv7）+ JVM 单元测试 + Gradle 构建 + 复制 APK 到 `dist/`；自动处理含空格路径
- Gradle 8.10.2 wrapper、AGP 8.7.3、Kotlin 2.0.21；Maven 优先使用阿里云镜像
- JVM 单元测试：`UiFormatTest`（字节/码率/保护时间/上游 URL/端口校验）、`StatusDataTest`（状态 JSON 解析）
- 版本号统一更新为 `0.2.0`（CLI、mobile 封装、Android）

### 实际验证（2026-12-28，未实机）

- Go：`go build ./...`、`go vet ./...`、`go test ./... -short -count=1` 全部通过
- gomobile bind：成功生成 AAR（约 10.7 MB），`libgojni.so` 包含 `arm64-v8a` 与 `armeabi-v7a`
- Android JVM 单元测试：7 项全部通过
- `lintDebug`：通过（0 error）
- `assembleDebug`：成功生成 APK（约 28.8 MB）；`aapt dump badging` 包名 `com.ebcache.tv`、versionName `0.2.0`、minSdk 24、targetSdk 35、原生架构 arm64-v8a/armeabi-v7a
- `apksigner verify`：通过（APK Signature Scheme v2，Android Debug 证书）
- 合并 Manifest 已确认 `specialUse` 前台服务类型及用途 property、`BootReceiver` 导出且仅匹配开机/包替换广播、设置页与服务不导出

### 尚未完成

- TCL 电视实机验证（安装、界面与遥控器焦点、前台服务后台存活、开机自启动、休眠唤醒、真实 Emby/EmbyBond 播放与六项验收）
- 正式发布签名（当前为 debug 签名 APK，仅用于实机验证）
- 可靠码率来源与缓存保护时间计算（当前仍返回 `null`，界面显示“未知（码率未知）”）

## v0.1.0 — 2026-12-28

首个独立原型版本，完成 Go 缓存代理核心与本机自动化验证。

### 新增

- 独立工程 `EBCache`（module `ebcache`，Go 1.23，仅标准库）
- `cmd/ebcache` 独立 CLI：JSON 配置 / 命令行参数 / 优雅退出
- `internal/proxy`：
  - 固定上游 HTTP/HTTPS 反向代理，默认监听 `127.0.0.1:18096`
  - 登录、API、图片、字幕、PlaybackInfo、进度上报、WebSocket 等透明透传
  - 保留入站 `Host` 转发，兼容 EmbyBond `/__embybond/media/<id>` 映射重定向
  - 上游绝对 `Location`/`Content-Location` 与小型 JSON/文本响应体 URL 重写为本地代理地址
  - `/__ebcache/status`、`/__ebcache/healthz`（仅回环访问）
  - 会话 key 含凭据指纹与媒体版本参数，账号/版本缓存隔离
- `internal/httprange`：RFC 9110 单字节 Range、Content-Range 解析与严格校验
- `internal/cache`：
  - `memory` 分块滑动窗口
  - `hybrid` 固定大小私有临时文件 + 内存热缓存 + 启动清理残留文件
  - 块 pin 防读取中被覆盖；固定容量上限；generation 独立窗口
- `internal/prefetch`：
  - `Range: bytes=0-0` 媒体 206 探测（路径 + 状态 + Content-Range + Content-Length + Content-Type + Accept-Ranges）
  - 打开 Range 时校验起点/total/Content-Length/ETag/Last-Modified/编码
  - 同 Host 或允许列表重定向跟随，跨主机剥离凭据，最多 5 跳
- `internal/session`：
  - 主动前向预读：每个 generation 一条持续流式 Range 读取，高水位节流，不按块新建请求
  - 低水位恢复（长时间无读取进展关闭空闲连接后）
  - 缓存内 Seek；缓存外 Seek 递增 generation 并隔离旧窗口
  - 窗口外小探测独立透传，不重置主窗口
  - 播放停止事件立即取消预读；空闲超时释放；会话数和窗口容量限制
  - 断流后从最后连续有效位置指数退避重连
- `internal/stats`：状态快照与 1 秒速率采样（未知码率返回 `null`）
- `mobile`：gomobile 兼容封装入口（Start/Stop/StatusJSON/DefaultConfigJSON），本版仅普通 Go 编译验证
- 自动化测试：Range/缓存/配置/重定向安全/EmbyBond 兼容/Seek/hybrid/高水位与空闲释放/关键验收测试

### 实际验证（2026-12-28）

- `go vet ./...` 通过
- `go test ./... -short` 全部通过
- 关键验收测试（20 Mbps 播放、40 Mbps 上游、断流 10 秒）通过：前向缓存 64.3 MiB，断流期间继续读取 24.4 MiB 且逐字节一致，恢复后缓存重新增长；上游长 Range 请求仅 2 次，重连 8 次，缓存峰值 81.2 MiB <= 128 MiB 上限

关键验收测试 `TestAcceptance_ForwardPrefetchOutageResume`（可控合成媒体源，播放器限速约 20 Mbps 消费，上游限速约 40 Mbps，画面数据逐字节与原始模式比对）：

| 指标 | 实测 |
| --- | --- |
| 上游速率 / 播放器消耗 | 40.1 Mbps / 19.9 Mbps |
| 播放器首字节等待 | 远小于 1 秒（不等待缓存填满） |
| 中断前连续前向缓存 | 64.3 MiB（>= 64 MiB 验收线） |
| 上游断流期间播放器继续读取 | 10 秒内 24.4 MiB，全部字节校验一致，无读取错误 |
| 恢复后缓存增长 | 从 39.8 MiB 恢复增长到 48.0+ MiB |
| 重连计数 | 8 次（断流期间按指数退避重试） |
| 上游长 Range 请求数 | 2 次（未按块拆分建连） |
| 总读取 / 上游实际服务 | 106.1 MiB / 154.4 MiB（预读量明显超过播放器读取量） |
| 缓存占用峰值 | 81.2 MiB <= 配置上限 128 MiB |
| 停止事件后 1.2 秒上游新增 | 0 字节（预读立即取消），宽限期后会话/缓存占用归零 |

### 当时尚未完成

- v0.2.0 Android TV App、前台服务、开机启动、TCL 实机验证（本机缺少 Android SDK/JDK/Gradle/gomobile）
- 可靠码率来源与缓存保护时间计算（当前为 `null`）
- HLS/DASH 缓存、多设备共享、Docker/NAS/Linux 部署、EmbyBond 遥测协议（v0.3.0 方向）