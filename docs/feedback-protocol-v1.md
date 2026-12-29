# Cache Feedback Protocol v1 兼容性说明（EBCache 侧）

本文件记录 EBCache v0.4.0 实现的反馈协议、字段语义、发送行为、配对约定与和 EmbyBond 的兼容边界。协议字段以任务书《EBCache 下一阶段开发任务》列出的 18 项为准；编写时 EmbyBond `origin/main`（`48d7e4d`，v0.5.20 共享核心）尚未包含任务书引用的 `docs/cache-feedback-v1.md` 及远程反馈/配对服务端实现，因此配对握手与远程接入属于 EBCache 侧已实现、**待 EmbyBond 侧对齐/联调**的能力。

## 1. 端点与兼容性

| 端点 | 方向 | 状态 | 说明 |
| --- | --- | --- | --- |
| `GET /__ebcache/feedback` | 本机管理接口（仅 loopback） | 保留 | 返回旧版 EmbyBond v0.5.19 可消费的顶层旧字段，并附带协议 v1 兼容超集字段 `protocol_version/device_id/seq/playback_rate/paused/starvation_duration_ms`；不暴露局域网 |
| `POST /__embybond/cache-feedback/v1` | EBCache → EmbyBond（可选） | 已实现客户端 | 目标地址由 `feedback.pairing_address` 派生，也可用 `feedback.endpoint` 直接覆盖；仅在协同开启、活跃播放且存在可靠 `media_session_id` 时发送 |
| `POST /__embybond/cache-pair/v1` | EBCache → EmbyBond（可选） | 客户端已实现，服务端待对齐 | 请求 `{"protocol_version":1,"device_id":"...","device_name":"...","pairing_code":"可选"}`，响应 `{"protocol_version":1,"token":"...","endpoint":"可选相对路径"}`；HTTP 404/405/501 视为旧版不支持，重定向拒绝 |

EBCache 始终只监听 `127.0.0.1`（Android 默认 `127.0.0.1:18096`），不会把本机 `/__ebcache/*` 管理接口暴露到局域网。EmbyBond 不可达、旧版本无端点或认证失败时，状态页显示原因并退避重试，独立直连 Emby 的缓存读写不受影响。

## 2. 协议 v1 JSON 字段（精确 18 项）

```json
{
  "protocol_version": 1,
  "device_id": "随机持久化的设备标识",
  "session_id": "EBCache 会话 ID",
  "media_session_id": "来自真实媒体响应头 X-EmbyBond-Media-Id",
  "seq": 12,
  "contiguous_forward_bytes": 104857600,
  "cache_capacity_bytes": 536870912,
  "forward_high_watermark_bytes": 480247808,
  "forward_low_watermark_bytes": 379143168,
  "estimated_bitrate_mbps": null,
  "playback_rate": null,
  "playback_active": true,
  "paused": null,
  "cache_state": "normal_prefetch",
  "starvation_count": 0,
  "starvation_duration_ms": 0,
  "reconnect_count": 0,
  "updated_at": 1790000000000
}
```

- `protocol_version`：整数 `1`
- `seq`：同一 `session_id` 内严格递增，新会话从 `1` 重新开始；待发快照被覆盖可能产生跳号，允许
- `contiguous_forward_bytes`：当前读取位 `readOffset` 之后连续可用且尚未交付给客户端的字节数，来源为 `Window.ContiguousEnd() - readOffset`，不累加不连续块或累计下载量；Seek 后按新位置重算
- `cache_capacity_bytes`：当前播放会话可用的固定缓存容量（默认 `max_sessions=1` 时等于全局 `cache.capacity_mib`）；全局预算与预留/临时文件/残留统计通过本机状态接口暴露
- `forward_high_watermark_bytes` / `forward_low_watermark_bytes`：当前会话（Session）的前向缓存高低水位
- `estimated_bitrate_mbps`、`playback_rate`、`paused`：无法从字节代理链路可靠获取时**必须为 `null`**，禁止伪造；`paused=null` 不等于播放器未暂停
- `playback_active`：主播放读取请求是否活跃（代理视角，不等同于播放器解码进度）
- `cache_state`：细分状态之一：`normal_prefetch`（正常预读）、`cache_sufficient`（缓存充足）、`waiting_upstream`（等待上游）、`downstream_paused`（下游暂停读取）、`cache_starving`（缓存饥饿）、`upstream_reconnecting`（上游重连）、`playback_ended`（播放结束）；兼容旧状态 `upstream_error_using_cache`/`not_using_cache` 等
- `starvation_count`：仅在主读取到达连续前沿并等待超过 150ms 阈值时按饥饿 episode 计一次，不统计短暂内部等待
- `starvation_duration_ms`：实际饥饿等待累计毫秒数（含进行中的饥饿等待）
- `reconnect_count`：当前会话上游重连次数
- `updated_at`：Unix 毫秒时间戳

## 3. 发送策略

- 仅当 `feedback.enabled=true`、`playback_active=true` 且 `media_session_id` 非空时发送远程反馈；`X-EmbyBond-Media-Id` 只从真实上游媒体响应中读取，缺失时状态为 `waiting_media_id`，不发送可影响调度的反馈
- 正常周期 1 秒一次；新播放/Seek/进入饥饿/上游重连/降级时触发即时快照，最小间隔 500ms（有限频率）
- 独立 goroutine 异步发送，HTTP 超时 2 秒，不阻塞缓存读写；最多保留一条待发送最新快照（`pending`），新快照覆盖旧快照，无无限队列
- 网络失败 500ms 起步指数退避，上限 10 秒；HTTP 401/403 标记 `auth_failed` 停止发送直到重新配对/重启；HTTP 404/405/501 标记 `unsupported`（旧版 EmbyBond）停止发送
- 播放结束（Emby 停止事件/会话淘汰/关闭）尽力发送 `playback_active=false`、`cache_state=playback_ended` 的快照，并停止周期反馈；服务停止后不再发送
- 认证头：`Authorization: Bearer <token>`（由配对获得并存入 Android Keystore 加密存储），附加 `X-EmbyBond-Feedback-Protocol: 1`

## 4. 设备标识与配对凭据

- `device_id`：128 位加密随机值（Android 为随机 UUID；Go 为 16 字节随机 hex），持久保存在应用私有空间/设备 ID 文件（0600），不使用硬件序列号、MAC 或用户账号
- Android 配对凭据（token）通过 Android Keystore AES-256-GCM 加密后存入私有 SharedPreferences（`SecureStore.kt`），不写明文、不进日志、不出现在状态接口；只作为内存配置传给 Go 核心
- 修改配对地址会清除旧 token，需重新配对
- EmbyBond 服务端当前尚无配对接口：EBCache 若收到 404/405/501 会显示“路由器 EmbyBond 版本不支持/配对失败”，独立缓存不受影响。待 EmbyBond 实现对应接口后即可联调；若 EmbyBond 采用不同配对路径/字段，只需调整 `internal/feedback/pair.go` 与文档即可，反馈发送器字段无需改动

## 5. 测试覆盖

本轮有限验证覆盖：协议恰好 18 个字段与 `null` 编码、`seq` 递增、`X-EmbyBond-Media-Id` 缺失不发送、停止事件结束快照、反馈不可达时独立缓存字节一致、连续切换影片全局预算不叠加、Seek 后前向缓存重算。真实路由器/电视联调见 CHANGELOG v0.4.0“待实机/联调验证”。