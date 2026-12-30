# EmbyCache

**选择你喜欢的播放器，缓存交给 EmbyCache。**

[English](README.md) · [下载安装](https://github.com/woosphinx/EBCache/releases) · [更新日志](CHANGELOG.md)

EmbyCache（EBCache）是一款专为 Emby 设计的轻量级独立主动预缓存代理，可缓解网络波动、瞬时降速与短时断流造成的播放卡顿。

不必为了缓存能力更换播放器。继续使用你喜欢的播放器，通过 EmbyCache 连接原有服务并使用原账号登录，无需修改播放器源码。

## 核心功能

- **主动预读：** 在播放器请求之前获取后续媒体数据。
- **循环缓存：** 复用有限的滑动缓存窗口，而不是保存完整影片。
- **全局固定容量缓存池：** 并发会话共享固定全局容量与临时文件预算；切换会话时先释放旧窗口再创建新窗口。
- **灵活的存储方式：** 支持纯内存缓存，以及私有临时文件与内存热缓存结合的混合模式。
- **自动恢复：** 无数据看门狗检测上游停流，从最后有效字节恢复；短时断流期间仍可消费已有缓存。
- **播放感知：** 小范围探测不会重置主播放窗口；拖动超出缓存范围时建立新窗口。
- **准确缓存状态：** 提供连续前向缓存、细分播放/缓存状态、饥饿 episode 与重连计数。
- **可选 EmbyBond 协同调度：** Cache Feedback Protocol v1 允许已配对的 Android TV 应用向 EmbyBond 发送缓存水位反馈；配对凭据通过 Android Keystore AES-256-GCM 保存，反馈默认关闭，不开启协同也可独立使用缓存。
- **Android TV 后台服务：** 适配遥控器的中文界面、可选开机自启动、前台服务后台运行及诊断页。
- **本地运行：** 无需云端账号或统计 SDK，Android 设置不保存 Emby 登录密码。

## 工作原理

```mermaid
flowchart LR
    A["Emby 服务器或 EmbyBond"] --> B["EmbyCache"]
    B <--> C["循环缓存"]
    B --> D["Emby 播放器"]
```

代理转发 Emby API 请求，通过流式 Range 连接提前获取符合条件的媒体数据。前向缓存达到高水位后减缓或暂停预读，而非下载整部影片。缓存无法创造带宽：长期吞吐低于媒体码率时，缓存仍会耗尽。

## 快速开始

### Android TV

1. 在 [Releases](https://github.com/woosphinx/EBCache/releases) 下载 APK，或按 [Android 指南](android/README.md) 构建当前 debug APK，安装至兼容的 Android TV 设备（Android 7.0 / API 24 或更高版本）。
2. 填写 Emby 服务器地址，或路由器上的 EmbyBond 服务地址。
3. 选择缓存容量及存储方式，默认 **512 MiB 混合缓存**。
4. 保存设置并启动服务，可按需启用开机自启动。
5. 在同一设备的播放器中填写 `http://127.0.0.1:18096`（或自定义端口），使用原账号登录。
6. 可选：在设置中开启 EmbyBond 协同调度，填写配对地址与配对码并配对；请仅在可信局域网使用。

### 电脑 / 命令行

使用 Go 1.23 或更新版本构建：

```sh
go build -o ebcache ./cmd/ebcache
./ebcache -upstream https://emby.example.com -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

Windows 下构建 `ebcache.exe` 后使用相同参数启动，也可使用带图形界面的 EmbyBond Desktop。参考 [配置示例](config.example.json)。

## 缓存协同与版本状态

- **Go 核心源码：** 0.4.0 新增 Cache Feedback Protocol v1 发送端与配对支持、全局固定容量缓存池、细分缓存状态、饥饿/重连统计及诊断信息。
- **Android 安装包：** 0.4.0 新增协同调度设置、配对与 Keystore 凭据加密存储、播放优先的精简首页、缓存诊断页及遥控器输入修复。Debug APK 使用 Android Debug 证书签名，覆盖安装需使用相同签名。
- **跨设备反馈：** EmbyBond 0.6.1 已实现接收端（`POST /__embybond/cache-pair/v1` 与 `POST /__embybond/cache-feedback/v1`）。详见 [Cache Feedback Protocol v1](docs/feedback-protocol-v1.md)。不启用反馈也可正常通过 EmbyBond 转发播放。
- Desktop 使用锁定的核心与额外桌面专用补丁（包括临时目录统一预算），这些并非独立 Android 版已具备的功能。

## 选择适合你的工具

三个项目均为专注于 Emby 播放的独立工具，不替代原有播放器，也不提供通用 VPN 功能。

| 项目 | 适用场景 |
| --- | --- |
| [EmbyBond](https://github.com/woosphinx/EmbyBond) | 在 OpenWrt 路由器上实现多线路播放加速 |
| [EmbyCache（EBCache）](https://github.com/woosphinx/EBCache) | 在 Android TV 或电脑上独立进行主动预缓存 |
| [EmbyBond Desktop](https://github.com/woosphinx/EmbyBond-Desktop) | 在 Windows 上使用带宽聚合与缓存 |

三个项目均可独立使用。家庭网络可以将路由器上的 EmbyBond 与播放设备上的 EmbyCache 搭配；Windows 则可使用 Desktop 在本机统一管理两个共享核心。

## 兼容性与使用限制

- 主动缓存要求稳定有效的 HTTP 字节范围媒体。不支持的 Range、HLS、DASH、直播、字幕及其他不符合条件的请求只做透传，不启用主动缓存。
- 缓存容量限制针对全局缓存池中的受限滑动窗口。会话停止或切换时会释放临时文件；清理中断可能留下有界残留，但仍计入临时文件预算。
- 可选跨设备反馈通过配置的局域网配对地址与配对码通信；请仅使用 HTTPS 或可信局域网，禁止把配对或反馈端点暴露到公网。
- 开机自启动及后台存活取决于 Android 固件与系统限制。更广泛的设备、断流及晚高峰验证仍待完成。
- 不提供永久下载或媒体导出功能。请遵守服务方的缓存和播放规则。

## 文档

- [Android TV 安装与构建指南](android/README.md)
- [配置、架构和状态接口](docs/technical.md)
- [Cache Feedback Protocol v1](docs/feedback-protocol-v1.md)
- [全部版本更新与验证记录](CHANGELOG.md)

## 许可证

[MIT](LICENSE)。EmbyCache 是独立开源项目，与 Emby 官方无隶属或背书关系。
