# EmbyBond Cache（EBCache）

EBCache 是一个运行在电视、电视盒子、NAS 或普通电脑上的轻量级 Emby 媒体缓存反向代理。它在播放器前方建立主动前向滑动窗口缓存：提前向上游读取播放器尚未消费的媒体字节，在网络波动、节点降速、短暂断流或上游无响应时继续用本地连续缓存交付，网络恢复后自动补充。

- 独立工程：独立目录、独立 Git 仓库、独立版本管理（当前 **v0.4.0**）
- 不修改 EmbyBond、生产路由器或 Emby 服务器
- 不依赖 EmbyBond 即可独立运行；开启可选 EmbyBond 协同调度后通过 Cache Feedback Protocol v1 异步上报缓存状态（不可达/未配对时自动退避，不影响独立缓存）
- 播放器只需把 Emby 服务器地址改为 `http://127.0.0.1:18096`（端口可配置）
- 不负责解码、转码、字幕渲染、海报墙或播放器功能

## 当前状态（v0.4.0）

v0.4.0 在 v0.3.2 共享核心基础上完成下一阶段开发（已完成本机有限验证与 Go/Android 构建；TCL 实机与 EmbyBond 服务端联调待执行）：

- **可选 EmbyBond 协同调度（Cache Feedback Protocol v1）**：本机 `GET /__ebcache/feedback` 保留并兼容旧字段；新增异步 `POST /__embybond/cache-feedback/v1`（18 个固定字段，`paused/playback_rate/estimated_bitrate_mbps` 无法可靠获取时为 `null`）；独立发送 goroutine、最多一条最新待发快照、1 秒周期 + 有限频率即时反馈、网络退避、停止事件尽力发送 `playback_ended`；无可靠 `X-EmbyBond-Media-Id` 不发送调度反馈；设备 ID 随机生成并持久化；Android 配对 token 用 Keystore AES-256-GCM 加密保存
- **全局固定容量共享缓存池**：`capacity_mib` 是全局预算；切换影片先取消预读、关闭并删除旧窗口/临时文件，再建立新窗口；`cacheReservedBytes/tempFileLogicalBytes/hotCacheBytes/tempDirUsedBytes/tempBudgetBytes/tempResidualBytes` 分别统计预留、活跃临时文件、内存热缓存、目录占用（含残留）与全局 temp 预算；预算不足或磁盘错误安全降级透明透传且不永久标记会话失效；内存热缓存上限全局分摊，避免磁盘与内存双重无上限占用
- **准确统计**：`contiguousForwardBytes` 改为 `Window.ContiguousEnd() - readOffset`（仅从当前读取位起连续可用且未交付字节），Seek 后按新位置重算；新增 `normal_prefetch/cache_sufficient/waiting_upstream/downstream_paused/cache_starving/upstream_reconnecting/playback_ended` 细分状态；饥饿按 150ms 阈值分 episode 计数并累计 `starvation_duration_ms`，不再把短暂内部等待算作卡顿；无法可靠判断的播放器暂停/倍速/码率一律 `null`
- **Android TV v0.4.0（versionCode 400）**：首页按播放优先展示服务状态、本地播放地址、缓存容量、当前前向缓存、预计保护时长、EmbyBond 协同状态与播放缓存状态；设置新增可选协同开关、配对地址/配对码与配对操作；新增诊断页（版本/Git 提交/协议范围、会话与媒体 ID、临时路径、缓存池预算、速率/重连/饥饿、协同设备/端点/最近成功/错误、最近日志）；修改配对地址清除旧凭据
- 详细协议与兼容边界见 [`docs/feedback-protocol-v1.md`](docs/feedback-protocol-v1.md)

### v0.3.0 已具备的稳定性基础

v0.3.0 是稳定性整改版本，已完成并通过本机自动化 / 静态验证：

- Go 独立缓存代理核心，仅使用标准库，无第三方依赖
- 上游无数据看门狗：`OpenRange` / `Body.Read` 等待数据超过 `no_data_timeout_sec`（默认 3 秒）后取消当前请求并退避重连，不清空已有缓存、不重建会话
- 缓存生命周期与并发安全整改：`Window` I/O 锁与关闭排空、块 pin、`TryReadAt` 降级读取；会话创建/淘汰受 `MaxSessions` 约束；统一锁顺序避免死锁
- 主播放请求、探测请求、Seek 请求区分：小范围探测不修改 `readOffset` / 主令牌 / generation / 预读；每次主请求使用独立令牌，旧请求不能推进游标或驱逐新窗口缓存；窗口外 Seek 重置 generation
- 上游错误分类：401/403 认证异常、404/410 媒体地址失效、429/5xx/网络错误可重试、Range 不支持/协议异常降级、本地缓存写入失败停止重试；实体 ETag/Last-Modified 变化时失效旧缓存
- 普通完整 GET 兼容：无 `Range` 的普通 GET 也可进入探测与缓存流程（返回 200）；Range GET 仍返回 206
- 状态状态机：扩展 `/__ebcache/status` 返回 `cacheState`、`cacheStateReason`、`playbackUsingCache`、`mainPlaybackActive`、`upstreamReconnecting`、`authAbnormal`、`mediaAddressInvalid`；Android TV 状态页已适配中文状态与“当前播放是否使用缓存 / 上游重连次数”
- Emby 登录 / API / WebSocket / 重定向透传（保留 Host，见下方 EmbyBond 兼容性）
- 媒体 key 纳入所有非凭据 query 参数哈希与完整凭据指纹；不同账号 / 媒体版本 / 转码参数不共享缓存
- **Android TV 客户端（v0.3.0）**：原生 Kotlin 中文界面、遥控器焦点、设置页、`specialUse` 前台服务、可选开机自启动、应用私有混合缓存、ARM64/ARMv7 gomobile AAR 与 APK 构建（详见 [`android/README.md`](android/README.md)）
- 一键可复现构建脚本 `android/scripts/build.ps1`

**尚未完成**：TCL 电视实机 8 项验证、正式发布签名、可靠码率来源（保护时间目前显示“未知”）。实机验证前不声称 APK 已在电视上运行成功。

## 目录结构

```
EBCache/
├── cmd/ebcache/          独立 CLI 入口
├── internal/
│   ├── proxy/            HTTP 反向代理、媒体识别、URL 重写、状态接口、稳定性测试
│   ├── cache/            分块滑动窗口：memory / hybrid，并发安全与块 pin
│   ├── prefetch/         上游 Range 客户端、探测、错误分类、实体校验、重定向限制
│   ├── session/          会话、主/探测/Seek 隔离、看门狗预读、资源回收
│   ├── httprange/        RFC 9110 单字节范围解析
│   ├── config/           JSON 配置与默认值/校验
│   └── stats/            轻量状态、状态机常量与速率统计
├── mobile/               gomobile 绑定入口（Android 通过 android/bind 调用）
├── android/              Android TV 工程（v0.3.0）
│   ├── bind/             独立 gomobile 绑定 module（不污染核心 go.mod）
│   ├── app/              Kotlin 原生电视界面 + 前台服务 + 单元测试
│   └── scripts/build.ps1 一键绑定、测试、构建 APK
├── dist/                 本地构建产物（被 .gitignore 忽略，不提交；GitHub Release 附件）
├── config.example.json   示例配置
├── README.md
├── CHANGELOG.md
├── LICENSE
└── go.mod
```

## 快速开始

要求 Go 1.23+（本机验证使用 Go 1.23.6）。

```powershell
cd EBCache
go build -o ebcache.exe ./cmd/ebcache
.\ebcache.exe -config config.example.json
```

或直接用命令行参数：

```powershell
.\ebcache.exe -upstream http://192.168.3.1:8096 -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

然后在原 Emby 播放器中修改一次服务器地址：

- 服务器：`http://127.0.0.1:18096`
- 用户名 / 密码：原 Emby 账号

示例中上游 `http://192.168.3.1:8096` 可以是 EmbyBond 在 OpenWrt 上的监听地址，也可以是普通 Emby 服务器地址。状态接口：`http://127.0.0.1:18096/__ebcache/status`（仅允许回环地址访问）。

### Android TV APK（v0.4.0）

构建前需准备 JDK 17、Android SDK（platform-tools、build-tools 35.0.0、platform android-35）、NDK r27c 与 gomobile；本机已补齐这些工具（安装在工程目录之外，不提交仓库）。构建命令：

```powershell
$env:JAVA_HOME="<JDK17路径>"
$env:ANDROID_HOME="<Android SDK路径>"
$env:ANDROID_NDK_HOME="<NDK r27c路径>"
powershell -ExecutionPolicy Bypass -File android\scripts\build.ps1
```

产物：`android\app\build\outputs\apk\debug\app-debug.apk`，并复制到 `dist\EBCache-v0.4.0-debug.apk`（debug 签名，仅用于实机验证）。安装与 TCL 实机验证步骤见 [`android/README.md`](android/README.md)。

### 配置项

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `listen` | `127.0.0.1:18096` | 本地监听地址，默认仅回环 |
| `upstream` | 必填 | `http://` 或 `https://` 上游，不允许内嵌账号密码 |
| `cache.capacity_mib` | `512` | 缓存容量（16 的倍数以上，至少 16） |
| `cache.mode` | `hybrid` | `memory`（纯内存）或 `hybrid`（内存热缓存 + 私有临时文件） |
| `cache.temp_dir` | 系统临时目录下 `ebcache` | hybrid 私有临时目录；Android 由 App 传入私有目录 |
| `cache.block_kib` | `1024` | 固定块大小（64 的倍数） |
| `cache.backward_mib` | `16` | 后向回退缓存保留量 |
| `cache.hot_mib` | `64` | hybrid 内存热缓存上限 |
| `prefetch.high_watermark` | `0.95` | 前向缓存高水位 |
| `prefetch.low_watermark` | `0.75` | 前向缓存低水位（空闲断连后恢复阈值） |
| `prefetch.chunk_kib` | `64` | 上游读取缓冲块大小 |
| `prefetch.pause_timeout_sec` | `20` | 播放器无进展达到该时长后关闭空闲上游连接，降到低水位再重开 |
| `prefetch.no_data_timeout_sec` | `3` | 上游无数据看门狗超时（秒，范围 1–120）；超时取消当前请求并从最后连续位置退避重连 |
| `session.idle_timeout_sec` | `600` | 客户端无访问后释放会话的期限 |
| `session.stop_grace_sec` | `15` | 收到停止事件后保留窗口的宽限期 |
| `session.max_sessions` | `1` | 最大并发播放会话；全局容量按有效会话份额切分且总预留不超过全局预算 |
| `session.small_probe_kib` | `1024` | 窗口外小范围探测透传阈值 |
| `tls.insecure_skip_verify` | `false` | 默认严格校验证书，不建议开启 |
| `feedback.enabled` | `false` | 是否开启可选 EmbyBond 协同调度反馈（默认关闭，独立缓存不受影响） |
| `feedback.pairing_address` | `""` | EmbyBond 基础地址（如 `http://192.168.3.1:8098`），派生反馈与配对端点；禁止内嵌账号/query/fragment |
| `feedback.endpoint` | `""` | 可选，直接覆盖 `POST /__embybond/cache-feedback/v1` 的完整地址 |
| `feedback.device_id` | `""` | 可选，显式设备 ID；留空时由 `device_id_file` 持久化随机生成（Android 用私有偏好随机 UUID） |
| `feedback.device_id_file` | `""` | Go 侧设备 ID 持久化文件（默认用户配置目录下 `ebcache/device-id`，0600） |
| `feedback.token` | `""` | 运行时配对凭据；Android 从 Keystore 加密存储读入内存后传入，禁止写入日志/状态 |
| `allowed_redirect_hosts` | `[]` | 允许媒体预读跟随的额外重定向主机名（跨主机时自动剥离凭据） |

`config.example.json` 中的地址仅为示例，请替换为实际上游地址。

## 核心设计说明

### 主动预读与滑动窗口

每个播放会话维护 `readOffset`（当前 HTTP 交付游标）、`fetchOffset`（连续已缓存终点）、`contiguousEnd`（等于 `fetchOffset`）、`cacheStart`（保留窗口起点）、`totalSize`、`cacheCapacity`、`sessionID`、`generation`。

- `forwardBytes = max(0, fetchOffset - readOffset)`，只统计连续可交付字节；有缺口的数据不计入保护能力
- 读取进度是 HTTP 交付位置，不等同于播放器真实解码进度（状态字段命名为 `contiguousForwardBytes`）
- 播放器读取慢于上游时，预读持续向前填充；到达高水位后按消费速度节流，保持单条上游长连接
- 播放器暂停且 20 秒无读取进展时，为避免长时间占用上游连接，主动关闭流；待缓存降至低水位后用新的 Range 从最后连续位置恢复（`prefetch.pause_timeout_sec` / `low_watermark`）
- 缓存达到上限后停止继续下载，不会无限增长

### v0.3.0 稳定性整改

- **上游无数据看门狗**：只在 `OpenRange` 与 `Body.Read` 等待上游数据期间启动 `no_data_timeout_sec` 计时器，每收到数据刷新；因高水位背压主动暂停读取时不误杀连接；超时取消当前请求并从最后连续写入位置 `pos` 退避重连，保留已有缓存、Session 与缓存读取，不把上游静默断流当作播放失败。每次请求结束都会取消并关闭 stream。
- **缓存生命周期与并发安全**：`cache.Window` 增加 I/O 读写锁，读/写期间固定块 pin；`Close` 先置关闭标记并唤醒等待者，再等待在途 I/O 完成后删除临时文件；`TryReadAt` 供降级 / 探测路径只读已缓存数据而不阻塞；`FileSize` 也受锁保护。Manager 创建会话全程持锁执行查重、按 `MaxSessions` 淘汰、创建窗口与插入，避免并发创建突破会话上限；锁顺序统一为 `ioMu -> w.mu` 与 `m.mu -> s.mu -> window`。
- **主播放 / 探测 / Seek 隔离**：每次主播放请求递增 `mainSeq` 并设置 `activeMain` 令牌，旧主请求不能推进 `readOffset` 或驱逐块；非 `fullGET` 且范围不超过 `small_probe_kib` 的小探测只在已缓存时用 `TryReadAt` 直接读，不修改 `readOffset` / 主令牌 / generation / 预读，未缓存时透明透传；位于 `[cacheStart, fetchOffset]` 内的非探测请求复用当前窗口，范围外才递增 generation 并重置窗口。
- **上游错误分类与实体校验**：401/403（认证异常）、404/410（媒体地址失效）、429/5xx/网络错误可重试（指数退避 300ms 起步、翻倍、上限 2s）；非 206、Range 不支持、`Content-Range` / 终点 / total / Content-Length 异常等协议问题进入降级，不再盲目重试；本地 `WriteAt` 失败停止重试并降级；ETag/Last-Modified 或 total 变化判定媒体实体变化，丢弃旧缓存。`boundedBody` 限制单次响应读取不超过声明的 `Content-Range` 长度。
- **普通完整 GET 兼容**：无 `Range` 的普通 GET 以 `fullGET=true` 进入探测与缓存流程，缓存命中/建立时返回 200；Range GET 仍返回 206；HLS/DASH/字幕/直播/多 Range/`If-Range`/不合法 Range/文件尾小探测明确透传并在状态中记录未使用缓存原因。
- **媒体 key 与认证指纹**：`sessionKey` 对全部非凭据 query 参数排序后做 sha256 截断（不存原文），避免不同媒体版本 / 转码参数共用缓存；`authFingerprint` 覆盖 `X-Emby-Token`、`X-Emby-Authorization`、`Authorization`、`X-MediaBrowser-Token`、`Cookie` 及 query 中凭据键（大小写不敏感）。

### 为什么不按缓存块新建 Range 请求

EmbyBond 会为每个单 Range 请求建立一次聚合会话并执行起播加速/媒体验证。若 EBCache 每 256KB/1MB 就新建 Range 请求，会造成 EmbyBond 频繁重复起播、额外 CPU 和备用线路流量。因此每个 generation 默认只有一条持续的流式 Range 请求（`bytes=start-`），缓存块与上游请求大小解耦。只有 seek 重置、上游断流/看门狗超时或长时间暂停后，才从最后连续有效位置重新发 Range。

### 两种缓存存储

- **memory**：固定大小块，`make([]byte, blockLen)` 按需分配，读写均有容量上限；不一次性分配整部影片
- **hybrid**：每个 generation 一个固定大小私有临时文件（容量即文件大小，不随播放增长），顺序写入循环槽位；最近若干块保留在内存热缓存（`hot_mib`），其余从文件读取；应用异常退出后下次启动清理 `ebcache-*.dat`
- 两种模式都不使用公共下载目录，不要求设备存储全盘权限

### HTTP Range 正确性

- 缓存单 Range GET：`bytes=start-`、`bytes=start-end`、`bytes=-suffix`、`bytes=0-`；普通无 Range GET 支持 200 响应缓存
- 探测必须收到真实 `206` + 合法 `Content-Range` + `Content-Type` 为媒体/二进制 + 非压缩编码；否则透明透传
- 预读打开 Range 时严格校验 `Content-Range` 起点/终点/total、`Content-Length`、ETag/Last-Modified 未变化，并限制读取不超过声明范围
- 上游忽略 Range 返回 200 时绝不当成指定偏移数据，缓存路径报错并回退透传
- 多 Range、`If-Range`、HEAD 透明透传
- 416 返回 `Content-Range: bytes */total`
- 请求上游显式使用 `Accept-Encoding: identity`，避免压缩偏移错位

### 明确透传不缓存

HLS（`.m3u8`/分段）、DASH（`.mpd`/`.m4s`）、动态转码（无稳定 206）、直播（`LiveStreamId`/LiveTV）、字幕（`.vtt/.srt/.ass/...`）、图片、普通 API/JSON、WebSocket。缓存不可用时回退透明代理，尽量不影响正常播放。

## 与 EmbyBond 兼容性（源码核对）

核对对象：`woosphinx/EmbyBond` 最新 main（v0.5.15）`internal/proxy/server.go`、`media.go`、`range.go` 与本地 0.5.7 源码。关键发现与处理：

1. **EmbyBond 的媒体映射地址**：`/__embybond/media/<随机ID>`。EmbyBond 在 API 代理的 `ModifyResponse` 中把远程媒体跳转改写为 `http://<入站 Host>/__embybond/media/<id>`，其中 `info.localAuth = out.Host`（入站 Host，在改写成上游 Host 之前记录）。
   - **EBCache 必须保留播放器的 Host 转发给上游**（`127.0.0.1:18096`），否则 EmbyBond 会把 Location 指向自己，播放器直接绕过 EBCache。`ReverseProxy.Rewrite` 已显式 `out.Host = in.Host`，并有自动化兼容测试。
2. **EmbyBond 媒体端点**只对单 Range 做聚合；多 Range、`If-Range`、非 Range 会走透传。EBCache 同样只对单 Range GET 与普通完整 GET 启用缓存，`/__embybond/media/` 作为强媒体候选，但最终仍以真实探测确认。
3. **上游绝对地址防绕过**：除保留 Host 外，EBCache 还会把响应 `Location`/`Content-Location` 以及 4 MiB 以内的 JSON/文本/XML 响应体中的上游 origin（`http(s)://上游Host`）改写为本地代理地址，防止上游返回绝对 URL 让播放器绕过缓存。
4. **重定向安全**：预读/探测只自动跟随相同 `Host`（含同端口）或 `allowed_redirect_hosts` 中的主机；跨主机重定向自动剥离 `Authorization`/`Cookie`/`X-Emby-Token` 等凭据，且最多 5 跳。API 透传的跳转原样交给客户端，不自动代客户端携带凭据跟随。

## 安全与隐私

- 默认只监听 `127.0.0.1`，不监听 `0.0.0.0`
- `/__ebcache/status`、`/__ebcache/healthz` 仅允许回环来源访问
- 只固定代理 `upstream`，不是开放代理
- 默认严格校验 HTTPS 证书（`insecure_skip_verify=false`）
- 登录/API/Cookie 正常透传，但日志与状态错误信息不含密码、Token、Cookie、完整签名 URL
- 不保存 Emby 明文密码，无账号系统、无统计/广告 SDK、不上传数据
- 会话 key 包含凭据指纹哈希（`sha256` 前 8 字节）与非凭据 query 参数哈希（`sha256` 前 8 字节），不存原始 query / 凭据；不同账号/媒体版本不共享缓存
- 媒体预读优先同源或允许列表重定向，跨主机剥离凭据
- 配置、临时缓存位于用户指定私有目录；Android 端由 App 使用私有空间

## 状态接口

`GET /__ebcache/status` 返回示例字段：

```json
{
  "serviceRunning": true,
  "upstreamConnected": true,
  "activeSessions": 1,
  "cacheCapacityBytes": 536870912,
  "cacheUsedBytes": 85144371,
  "contiguousForwardBytes": 67420160,
  "upstreamMbps": 40.1,
  "downstreamMbps": 19.9,
  "estimatedBitrateMbps": null,
  "estimatedProtectionSeconds": null,
  "cacheHitBytes": 111336448,
  "discardedBytes": 0,
  "reconnectCount": 0,
  "lastError": "",
  "cacheState": "accelerating",
  "cacheStateReason": "",
  "playbackUsingCache": true,
  "mainPlaybackActive": true,
  "upstreamReconnecting": false,
  "authAbnormal": false,
  "mediaAddressInvalid": false
}
```

`cacheState` 取值：

| 值 | 含义 |
| --- | --- |
| `service_stopped` | 服务未启动 |
| `waiting_playback` | 等待主媒体播放请求 |
| `building` | 正在建立连续前向缓存 |
| `accelerating` | 已有连续前向缓存并持续预读加速 |
| `sufficient` | 前向缓存接近高水位或已缓存到文件末尾 |
| `upstream_error_using_cache` | 上游异常，仍使用已有连续缓存播放 |
| `upstream_reconnecting` | 上游异常且当前无可用前向缓存，正在重连 |
| `not_using_cache` | 当前播放未使用缓存（附带原因） |

- `estimatedBitrateMbps` / `estimatedProtectionSeconds` 在无法可靠获得媒体码率时返回 `null`（未知），不伪造结果
- `upstreamMbps` / `downstreamMbps` 按 1 秒采样更新
- `contiguousForwardBytes` 是播放位置之后连续有效缓存量（基于 HTTP 交付游标，不等同解码进度）
- `cacheUsedBytes` 包含保留的后向缓存与热缓存占用
- `authAbnormal` / `mediaAddressInvalid` 分别提示认证异常与媒体地址失效；`upstreamReconnecting` 表示预读任务正在退避重连

## 实际验证结果（2026-12-29，v0.4.0，本机 Windows，不连接电视/路由器）

按任务书仅做有限验证，不运行完整压力测试/循环矩阵/真实媒体播放：

| 验证项 | 结果 |
| --- | --- |
| 格式与静态检查 | `gofmt -l` 无输出；`go vet ./...` 通过 |
| Go 全量测试 | `go test -count=1 -timeout=120s ./...` 全部通过（约 79 秒，含 v0.3 回归与 v0.4 定向测试） |
| `TestV040GlobalPoolAcrossMovieSwitch` | 通过：连续切换两部影片后仅 1 个活跃会话，预留/已用不超过全局容量，临时目录仅 1 个窗口且不超预算 |
| `TestV040SeekRecomputesForwardCache` | 通过：窗口外 Seek 后 `contiguousForwardBytes` 从新读取位重算 |
| `TestV040FeedbackUnreachableStandaloneCacheWorks` | 通过：反馈端点不可达进入退避，独立缓存读取字节完全一致 |
| `TestProtocolV1JSONShape` / `TestV040FeedbackProtocolV1AndEndState` / `TestV040NoMediaIDNoFeedback` | 通过：协议恰好 18 字段与 `null` 编码、`seq` 递增、仅真实 `X-EmbyBond-Media-Id` 才发送、停止发送 `playback_ended` |
| Android 构建 | `gomobile bind`、`testDebugUnitTest`（7 项通过）、`assembleDebug` 全部成功，产物 `dist/EBCache-v0.4.0-debug.apk`：43,294,840 字节，SHA-256 `22A1655CEAE5063C1E88795A950FC4F79D9FFCAF6927B0727AA335AD6C3651A1`（2026-12-30 输入法修复提交 `c45f2ba`） |
| APK 元数据/签名 | 包名 `com.ebcache.tv`，versionName `0.4.0`（versionCode 400），minSdk 24，targetSdk 35，`apksigner verify` 通过（v2，Android Debug 证书） |

**本机仍无法运行 Go `-race`**（缺 Windows cgo C 编译器）；race 由 Linux CI 或后续环境补跑。**未验证**：TCL 实机安装/遥控器操作/新设置与诊断页/配对流程/真实播放与饥饿统计/退出播放器后缓存释放（第 8 项）、EmbyBond 服务端真实反馈与配对端点联调、真实媒体会话 ID 注入。未验证前不声称 APK 已在 TCL 上运行成功。

## 实际验证结果（2026-12-28，v0.3.0，本机 Windows）

### Go 核心（Go 1.23.6）

自动化测试位置：`internal/proxy/proxy_test.go`、`internal/proxy/stability_test.go`、`internal/cache/cache_test.go`、`internal/httprange/httprange_test.go`、`internal/prefetch/source_test.go`、`internal/config/config_test.go`。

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

v0.3.0 新增 6 项稳定性测试（`internal/proxy/stability_test.go`）：

- `TestWatchdogSilentStallCancelsAndResumes`：上游首条长 Range 静默停流，看门狗超时取消并重连，已写入缓存保留
- `TestSmallProbesDoNotDisturbMainPlayback`：小探测不改变 `readOffset`、主令牌、generation 与预读状态
- `TestPermanentHTTPErrorsStopRetrying`：401/404 等永久错误不盲目重试，分别标记认证异常 / 媒体地址失效
- `TestByteConsistencyAcrossReconnectAndSeek`：断流重连与 Seek 后字节逐字节一致
- `TestFullFileGETCachedAs200`：普通完整 GET 以 200 交付并进入缓存
- `TestConcurrentSeekAndGenerationSwitch`：并发 Seek 与 generation 切换安全

缓存并发关闭安全测试 `TestConcurrentReadWriteCloseSafety`（memory 与 hybrid 两种模式）通过；配置测试增加 `no_data_timeout_sec` 默认值与非法值校验。

运行方式：

```powershell
go build ./...
go vet ./...
go test ./... -short -count=1 -timeout 60s
go test ./internal/proxy -run "TestWatchdog|TestSmallProbes|TestPermanentHTTP|TestByteConsistency|TestFullFileGET|TestConcurrentSeek" -short -count=1 -timeout 60s
```

**实际结果（2026-12-28）**：`gofmt -l` 无输出；`go build ./...`、`go vet ./...` 通过；`go test ./... -short -count=1 -timeout=60s` 全部通过（cache / config / httprange / prefetch / proxy 均 ok）。

**race 检查**：本机 Windows 缺少可用的 cgo C 编译器（用 NDK clang 亦缺少标准 C 头文件 `stdlib.h`），因此本地无法运行 race；已通过 GitHub Actions Linux（`ubuntu-latest` + Go 1.23.x）补跑 `go test -race ./... -short -count=1 -timeout=180s`，结果通过（run 52215583383）。后续由 `.github/workflows/race-check.yml` 在 Go 源码变更时自动复验。

### Android TV v0.3.0（构建与静态验证，尚未实机）

| 验证项 | 结果 |
| --- | --- |
| 工具链 | Temurin JDK 17.0.21.1+2、Android SDK platform-tools 37.0.4、build-tools 35.0.0、platform android-35、NDK r27c、Gradle 8.10.2、AGP 8.7.3、Kotlin 2.0.21、gomobile（x/mobile 最新版）均已安装可用 |
| gomobile bind | 成功重新生成 AAR，含 `arm64-v8a/libgojni.so` 与 `armeabi-v7a/libgojni.so` |
| JVM 单元测试 | 7 项全部通过（`UiFormatTest` 4 项 + `StatusDataTest` 3 项，含 v0.3 状态字段断言） |
| Android Lint | `lintDebug` 通过（0 error，38 warning） |
| APK 构建 | `assembleDebug` 成功，`dist/EBCache-v0.3.0-debug.apk`：28,999,314 字节，SHA-256 `AAB488FB8634A92BFAA70E4A70186B0F75727261B9A7E68D948D91E4098CB83C` |
| APK 元数据 | 包名 `com.ebcache.tv`，versionName `0.3.0`，versionCode `300`，minSdk 24，targetSdk 35，原生架构 `arm64-v8a`、`armeabi-v7a`，Leanback 启动入口，TV banner |
| APK 签名 | `apksigner verify` 通过（APK Signature Scheme v2，Android Debug 证书，debug 签名仅用于实机验证） |
| Manifest | `EbCacheService` 为 `specialUse` 前台服务并声明用途 property；`BootReceiver` 仅监听开机与包替换；设置页与服务均不导出 |
| Go 核心回归 | `go build ./...`、`go vet ./...`、`go test ./... -short -count=1 -timeout=60s` 全部通过 |

**未验证**：TCL 电视实机安装与运行、配置现有 EmbyBond 路由器地址、播放器登录/媒体库/播放、连续前向缓存增长、模拟上游短时中断继续读取缓存、恢复后缓存增长、拖动进度条恢复、退出播放器缓存任务停止释放（步骤见 `android/README.md`）。未验证前不声称 APK 已在 TCL 上运行成功。

## 已知限制与下一阶段

- **v0.4.0 已完成 Cache Feedback Protocol v1、全局固定容量缓存池、状态/饥饿统计、Android 新首页/协同设置/安全存储/诊断页、本机有限验证与 Go/Android 构建；TCL 实机 8 项验证、EmbyBond 服务端配对/反馈联调与正式发布签名尚未完成**
- 码率/缓存保护时间目前仍返回 `null`，界面如实显示“未知（码率未知）”；任务书要求未知时不伪造
- HLS/DASH/动态转码明确透传，不做缓存
- 仅单上游；不支持多设备共享缓存、Docker/NAS 原生部署、EmbyBond 遥测协议（按任务书留到后续版本）
- 跨主机媒体重定向默认不跟随；如实际环境需要，显式配置 `allowed_redirect_hosts`（跨主机自动剥离凭据）
- 状态接口为只读且仅回环；当前没有 Web 管理后台
- Debug APK 使用 Android Debug 证书，仅用于 TCL 实机验证；正式分发前需建立发布签名，密钥不得提交仓库
- 本机 Windows 缺少 cgo C 编译器，无法在本地运行 race；已通过 GitHub Actions Linux 补跑 `go test -race ./... -short` 并通过（run 52215583383），后续 Go 源码变更由 `.github/workflows/race-check.yml` 自动复验

## 许可证

MIT，见 `LICENSE`。