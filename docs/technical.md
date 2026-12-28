# EmbyCache 技术说明

[English README](../README.md) · [中文介绍](../README.zh-CN.md) · [统一更新日志](../CHANGELOG.md)

本文件记录当前配置、架构、媒体传输语义及状态接口。版本变化与验证记录统一在 CHANGELOG.md 中维护。程序内部名称、命令、API 路径暂保持 EBCache 不变。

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
├── README.zh-CN.md
├── docs/technical.md
├── CHANGELOG.md
├── LICENSE
└── go.mod
```

## 配置项

| 字段 | 默认 | 说明 |
| --- | --- | --- |
| `listen` | `127.0.0.1:18096` | 本地监听地址，默认仅回环 |
| `upstream` | 必填 | `http://` 或 `https://` 上游，不允许内嵌账号密码 |
| `cache.capacity_mib` | `512` | 缓存容量（至少 16 MiB） |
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
| `session.max_sessions` | `1` | 最大并发播放会话；容量按会话数均分（受最小缓存块数限制）；不是严格磁盘全局配额 |
| `session.small_probe_kib` | `1024` | 窗口外小范围探测透传阈值 |
| `tls.insecure_skip_verify` | `false` | 默认严格校验证书，不建议开启 |
| `allowed_redirect_hosts` | `[]` | 允许媒体预读跟随的额外重定向主机名（跨主机时自动剥离凭据） |

[config.example.json](../config.example.json) 中的地址仅为示例，请替换为实际上游地址。

## 核心设计说明

### 主动预读与滑动窗口

每个播放会话维护 `readOffset`（当前 HTTP 交付游标）、`fetchOffset`（连续已缓存终点）、`contiguousEnd`（等于 `fetchOffset`）、`cacheStart`（保留窗口起点）、`totalSize`、`cacheCapacity`、`sessionID`、`generation`。

- `forwardBytes = max(0, fetchOffset - readOffset)`，只统计连续可交付字节；有缺口的数据不计入保护能力
- 读取进度是 HTTP 交付位置，不等同于播放器真实解码进度（状态字段命名为 `contiguousForwardBytes`）
- 播放器读取慢于上游时，预读持续向前填充；到达高水位后按消费速度节流，保持单条上游长连接
- 到达高水位且 20 秒无读取进展时，为避免长时间占用上游连接，主动关闭流；待缓存降至低水位后用新的 Range 从最后连续位置恢复（`prefetch.pause_timeout_sec` / `low_watermark`）
- 窗口达到高水位后节流，循环复用已释放的块。每个窗口容量有限，但不同会话切换时新旧文件可能短暂并存；全局磁盘硬上限尚未实现。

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

核对对象：`woosphinx/EmbyBond` 此前审查的 main（v0.5.15）`internal/proxy/server.go`、`media.go`、`range.go` 与本地 0.5.7 源码。关键发现与处理：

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
- 登录/API/Cookie 正常透传，但日志和状态设计上避免记录密码、Token、Cookie、完整签名 URL
- 不保存 Emby 明文密码，无账号系统、无统计/广告 SDK、不上传数据
- 会话 key 包含凭据指纹哈希（`sha256` 前 8 字节）与非凭据 query 参数哈希（`sha256` 前 8 字节），会话 key 不存原始 query / 凭据；上游请求所需的 URL 和请求头仍在内存中保留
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
- `cacheUsedBytes` 统计当前有效会话保留的媒体数据（包含后向数据），不等于实际磁盘占用或进程内存占用
- `authAbnormal` / `mediaAddressInvalid` 分别提示认证异常与媒体地址失效；`upstreamReconnecting` 表示预读任务正在退避重连


## 开发与验证

核心构建使用 Go 1.23+；Android 构建见 [android/README.md](../android/README.md)。

```bash
go build ./...
go vet ./...
go test ./... -short -count=1 -timeout=60s
```

支持 cgo 的环境可额外运行 `go test -race ./... -short -count=1 -timeout=180s`。完整历史与实际验证结果见 [CHANGELOG.md](../CHANGELOG.md)。
