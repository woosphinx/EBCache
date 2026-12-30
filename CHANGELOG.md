# Changelog / 更新日志

本文件统一记录所有版本，不再为每个版本创建独立日志文件。

## v0.4.0 — 2026-12-29

下一阶段开发：可选 EmbyBond 协同调度（Cache Feedback Protocol v1）、全局固定容量缓存池审计与完善、准确的连续前向缓存/状态/饥饿统计、Android TV 协同设置/配对/诊断页。基线 `woosphinx/EBCache` `origin/main` `c98230b`（Go 核心 v0.3.2）。

### 版本记录

- Go 核心：`0.4.0`（CLI `cmd/ebcache`、`mobile.Version`、`feedback.CoreVersion`）
- Android TV：`0.4.0`（versionCode `400`）
- Git 基线：`c98230b`；v0.4.0 源码提交：`427d6b8`；2026-12-30 Android TV 输入法修复提交：`c45f2ba`（最终 APK `BuildConfig.GIT_COMMIT` 嵌入 `c45f2ba`）
- 反馈协议范围：Cache Feedback Protocol `v1`（字段集固定 18 项；`paused`/`playback_rate`/`estimated_bitrate_mbps` 无法可靠获取时严格发送 `null`）

### 新增与整改

- **Cache Feedback Protocol v1（`internal/feedback`）**
  - 统一字段：`protocol_version, device_id, session_id, media_session_id, seq, contiguous_forward_bytes, cache_capacity_bytes, forward_high_watermark_bytes, forward_low_watermark_bytes, estimated_bitrate_mbps, playback_rate, playback_active, paused, cache_state, starvation_count, starvation_duration_ms, reconnect_count, updated_at`
  - 保留本机 `GET /__ebcache/feedback`（旧字段保持顶层兼容，并附带协议 v1 兼容超集字段）；新增可选异步 `POST /__embybond/cache-feedback/v1`
  - 独立 goroutine 异步发送，最多保留一条最新待发快照（新快照覆盖旧快照，无无限队列），不阻塞缓存读写；正常 1 秒一次，Seek/新播放/进入饥饿/重连/降级时以 500ms 最小间隔即时反馈；网络失败 500ms 起指数退避至 10s；播放停止时尽力发送 `playback_ended` 并停止周期反馈
  - 仅开启协同、存在活跃播放且从真实媒体响应头读到可靠 `X-EmbyBond-Media-Id` 时发送；无可靠媒体标识时状态为 `waiting_media_id` 且不发送可影响调度的反馈
  - `device_id` 使用 128 位随机值并持久化（Android 私有偏好/Go 设备 ID 文件，0600）；不使用硬件序列号/MAC/账号
  - 配对客户端：`POST {pairing_address}/__embybond/cache-pair/v1`，拒绝重定向与 ambient proxy，错误不包含响应体/Token；Android 配对凭据使用 Android Keystore AES-256-GCM 加密存储（`SecureStore.kt`），不落明文 SharedPreferences
  - 路由器不可达/旧版 EmbyBond 无端点/认证失败时记录状态并退避，独立直连缓存读写完全不受影响
- **全局固定容量共享缓存池（`internal/session`、`internal/cache`、`internal/stats`）**
  - 合入 Desktop 补丁的跨平台通用能力：`cache.Window.Stats()`（容量/已用/热缓存/逻辑文件大小/块数）、`WindowFileSize()`、`TempDirUsage()`；`Manager` 增加 `createMu` 串行创建与先淘汰释放旧会话再建新窗口；状态增加 `cacheReservedBytes/tempFileLogicalBytes/hotCacheBytes/tempDirUsedBytes/tempBudgetBytes/tempResidualBytes`
  - 全局预算按有效并发会话份额切分并约束最低份额，保证预留窗口总容量不叠加超过全局 `capacity_mib`；淘汰/停止/新影片时先取消预读、关闭并删除旧临时文件再创建新窗口
  - 全局 temp-file 预算覆盖所有活跃窗口、未完成写入的固定预留空间以及无法删除的临时残留文件；预算不足或磁盘错误时不再把会话错误标记 `invalid`，而是安全降级透明透传，后续请求可重试
  - 内存热缓存上限按全局 `hot_mib` 在会话间分摊，避免磁盘与内存双重无上限占用；不后台下载整部影片，高水位/固定滑动窗口持续生效
  - `ResponseHeaderTimeout` 提升至 60s，创建失败原因附带脱敏错误
- **准确状态与前向缓存/饥饿/暂停统计（`internal/session`、`internal/stats`）**
  - 前向缓存直接由 `Window.ContiguousEnd() - readOffset` 计算，仅统计从当前读取位开始连续可用且尚未交付的字节，不累加不连续块或累计下载量；Seek 重置后立即按新位置重算
  - 新增细分状态：`normal_prefetch`（正常预读）、`cache_sufficient`（缓存充足）、`waiting_upstream`（等待上游）、`downstream_paused`（下游暂停读取）、`cache_starving`（缓存饥饿）、`upstream_reconnecting`（上游重连）、`playback_ended`（播放结束）；保留旧兼容状态
  - 饥饿计数仅在主读取到达连续前沿且等待超过 150ms 阈值时按“饥饿 episode”计一次，并累计实际等待毫秒数 `starvation_duration_ms`，不把每次内部短等待都计为卡顿
  - 代理无法可靠判断播放器暂停/倍速/码率时，协议 v1 的 `paused`/`playback_rate`/`estimated_bitrate_mbps` 发送 `null`，禁止伪造
- **Android TV v0.4.0（`android/`，versionCode 400）**
  - 首页精简并按播放优先排序：服务状态、本地播放地址、缓存容量（已用/总量）、当前前向缓存、预计缓存保护时长、EmbyBond 协同状态、播放缓存状态；新增“诊断”入口
  - 设置页新增可选“EmbyBond 协同调度”开关、配对地址、配对码（可选）与“配对并保存凭据”操作；修改配对地址会清除旧凭据；配对凭据通过 Android Keystore 加密保存
  - 新增诊断页：Android/Go 核心/Git 提交/协议版本、会话 ID、媒体会话 ID、临时目录路径、缓存池预算明细、上游/交付速率、重连与饥饿统计、协同设备 ID/端点/最近成功/错误、最近日志
  - `StatusData.kt` 解析全部新增字段；`UiFormat.kt` 增加缓存状态/协同状态中文标签与配对地址校验；`MainActivity`/`SettingsActivity` 刷新不重复创建 Go 预读或反馈任务
  - `EbCacheService` 将协同配置（token 来自安全存储，仅内存传给 Go）注入启动配置；`android/scripts/build.ps1` 输出 `EBCache-v0.4.0-*.apk`；Gradle 构建期从 `.git` 读取短提交号写入 `BuildConfig.GIT_COMMIT`
- **文档**
  - 新增 [`docs/feedback-protocol-v1.md`](docs/feedback-protocol-v1.md)：字段表、端点、发送行为、配对约定、兼容性说明与 EmbyBond 侧待对接项
  - README、`config.example.json`、`android/README.md` 更新至 v0.4.0

### 修复（2026-12-30，Android TV 实机反馈）

- Android TV 设置页所有 `EditText` 显式绑定点击监听并在点击/确认键时请求焦点与调用 `InputMethodManager.showSoftInput`；修复配对地址、配对码输入框按遥控器确认键不弹输入法而被焦点导航跳到“停止服务”的问题（上游地址、本地端口输入框同步修复）

### 有限验证（2026-12-29，本机 Windows，不连接电视/路由器/真实媒体）

按任务书仅执行 5 项有限验证（测试总耗时约数秒，不含首次编译）：

1. `TestV040GlobalPoolAcrossMovieSwitch`：连续切换两部影片后仅 1 个活跃会话，`cacheReservedBytes/cacheUsedBytes <= cacheCapacityBytes`，临时目录仅 1 个活跃窗口文件且不超过预算 → 通过
2. `TestV040SeekRecomputesForwardCache`：窗口外 Seek 后 `contiguousForwardBytes` 从新读取位重算，不再保留旧前向缓存量 → 通过
3. `TestV040FeedbackUnreachableStandaloneCacheWorks`：反馈端口不可达时进入退避，独立缓存读取字节完全一致且状态正常 → 通过
4. `TestProtocolV1JSONShape`、`TestV040FeedbackProtocolV1AndEndState`、`TestV040NoMediaIDNoFeedback`：协议恰好 18 个字段、未知值为 `null`、`seq` 递增、真实响应头 `X-EmbyBond-Media-Id` 才发送、停止事件发送 `playback_ended` → 通过
5. 构建与静态验证：`gofmt -l` 无输出；`go vet ./...` 通过；`go test -count=1 -timeout=120s ./...` 全量通过（`internal/cache/config/feedback/httprange/prefetch/proxy` 均 ok，总耗时约 79 秒，其中 proxy 约 73 秒，含既有回归与 v0.4 定向测试）；Android `testDebugUnitTest` 7 项全部通过（`UiFormatTest` 4、`StatusDataTest` 3），`assembleDebug` 成功（`BUILD SUCCESSFUL`），debug APK 产物 `dist/EBCache-v0.4.0-debug.apk`（2026-12-30 输入法修复后重建）：43,294,840 字节，SHA-256 `22A1655CEAE5063C1E88795A950FC4F79D9FFCAF6927B0727AA335AD6C3651A1`；`aapt dump badging` 为 `com.ebcache.tv` / versionName `0.4.0` / versionCode `400` / minSdk 24 / targetSdk 35；`apksigner verify` 通过（v2，Android Debug 证书）。未运行完整压力测试/循环矩阵/真实媒体播放。本轮本机仍无法运行 Go `-race`（缺 Windows cgo C 编译器），race 需由 Linux CI 或后续环境补跑

### 待实机/联调验证（本轮明确未执行）

- Android TV 设备安装 v0.4.0 APK、遥控器操作新设置/诊断页、配对流程与新界面焦点
- Android TV 实机播放验证（含第 8 项“退出播放器后缓存停止释放”及 v0.4 新状态/饥饿统计）
- EmbyBond 服务端提供匹配的 `POST /__embybond/cache-feedback/v1` 与 `POST /__embybond/cache-pair/v1` 后，做真实路由器协同调度联调与认证/断网退避测试
- 真实 Emby 媒体会话 ID 响应头分发（EmbyBond 注入）与现场码率/倍速/暂停数据（当前协议按规范发送 `null`）

## v0.3.0 — 2026-12-28

稳定性整改：上游无数据看门狗、缓存生命周期与并发安全、主播放/探测/Seek 隔离、错误分类与实体校验、普通完整 GET 缓存兼容（源码、自动化测试与 debug APK 构建已完成，待 Android TV 实机验证）。

### 新增与整改

- **配置**
  - `prefetch.no_data_timeout_sec`（默认 `3`，校验范围 `1..120`），`config.example.json` 同步加入
- **上游无数据看门狗（`internal/session/prefetch.go`）**
  - 仅在 `OpenRange` 与 `Body.Read` 等待上游数据时启动计时器，每收到数据刷新；高水位 `waitWriteBudget` 暂停期间不误杀连接
  - 超时取消当前请求并从最后连续写入位置 `pos` 退避重连，不清空缓存、不重建 Session、不中断正在读取的缓存；请求结束取消并关闭 stream
- **缓存生命周期与并发安全（`internal/cache/cache.go`）**
  - `Window` 增加 `ioMu` 读写锁保护文件 I/O，读写期间固定块 pin；`Close` 先置关闭标记并唤醒等待者，再等待在途 I/O 结束，然后清理块、元数据并删除临时文件（锁顺序 `ioMu -> w.mu`）
  - 新增 `TryReadAt` 只读已缓存数据、不阻塞；`FileSize()` 纳入锁保护
- **Session 主播放 / 探测 / Seek 区分（`internal/session/session.go`、`manager.go`）**
  - `Handle` 增加 `fullGET` 参数：无 Range 的普通完整 GET 进入缓存流程并返回 200，Range GET 返回 206
  - 小范围探测（非 `fullGET` 且 `rangeLen <= small_probe_kib`）仅在已缓存时用 `TryReadAt` 读取，不修改 `readOffset`、主令牌、generation 或预读；未缓存时透明透传
  - 每次主请求递增 `mainSeq` 并设置 `activeMain` 令牌，旧主请求不能推进 `readOffset` 或驱逐块；`onDelivered` 仅接受当前有效主令牌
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

### 实际验证（2026-12-28，本机 Windows，未实机）

- Go：`gofmt -l` 无输出；`go build ./...`、`go vet ./...` 通过；`go test ./... -short -count=1 -timeout=60s` 全部通过
- race：本机 Windows 缺少可用 cgo C 编译器（NDK clang 亦缺少 `stdlib.h`），本地无法执行；已通过 GitHub Actions Linux（ubuntu-latest + Go 1.23.x）运行 `go test -race ./... -short -count=1 -timeout=180s` 并通过（run 52215583383），后续由 `.github/workflows/race-check.yml` 自动复验
- Android：`gomobile bind`（arm64 + armv7，API 24+）成功；JVM 单元测试 7 项全部通过；`lintDebug` 通过（0 error，38 warning）；`assembleDebug` 成功
- APK：`dist/EBCache-v0.3.0-debug.apk`，28,999,314 字节，SHA-256 `AAB488FB8634A92BFAA70E4A70186B0F75727261B9A7E68D948D91E4098CB83C`；`aapt dump badging` 为 `com.ebcache.tv` / versionName `0.3.0` / versionCode `300` / minSdk 24 / targetSdk 35；`apksigner verify` 通过（v2，Android Debug 证书）

### 尚未完成

- Android TV 设备实机 8 项验证（安装启动、配置上游、登录/媒体库/播放、连续前向缓存增长、模拟上游短时中断继续读取缓存、恢复后缓存增长、拖动进度条恢复、退出播放器缓存任务停止释放）
- 正式发布签名（当前为 debug 签名 APK，仅用于实机验证）
- 可靠码率来源与缓存保护时间计算（当前仍返回 `null`）

## v0.2.0 — 2026-12-28

Android TV 客户端、gomobile 绑定与完整构建工具链（源码与 APK 构建已完成，待 Android TV 实机验证）。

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

- Android TV 设备实机验证（安装、界面与遥控器焦点、前台服务后台存活、开机自启动、休眠唤醒、真实 Emby/EmbyBond 播放与六项验收）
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
  - 播放停止事件立即取消预读；空闲超时释放；全局会话/容量限制
  - 断流后从最后连续有效位置指数退避重连
- `internal/stats`：状态快照与 1 秒速率采样（未知码率返回 `null`）
- `mobile`：gomobile 兼容封装入口（Start/Stop/StatusJSON/DefaultConfigJSON），本版仅普通 Go 编译验证
- 自动化测试：Range/缓存/配置/重定向安全/EmbyBond 兼容/Seek/hybrid/高水位与空闲释放/关键验收测试

### 实际验证（2026-12-28）

- `go vet ./...` 通过
- `go test ./... -short` 全部通过
- 关键验收测试（20 Mbps 播放、40 Mbps 上游、断流 10 秒）通过：前向缓存 64.3 MiB，断流期间继续读取 24.4 MiB 且逐字节一致，恢复后缓存重新增长；上游长 Range 请求仅 2 次，重连 8 次，缓存峰值 81.2 MiB <= 128 MiB 上限

### 尚未完成

- v0.2.0 Android TV App、前台服务、开机启动、Android TV 实机验证（本机缺少 Android SDK/JDK/Gradle/gomobile）
- 可靠码率来源与缓存保护时间计算（当前为 `null`）
- HLS/DASH 缓存、多设备共享、Docker/NAS/Linux 部署、EmbyBond 遥测协议（v0.3.0 方向）