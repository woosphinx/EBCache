# EmbyCache

**选择你喜欢的播放器，缓存交给 EmbyCache。**

[English](README.md) · [下载安装](https://github.com/woosphinx/EBCache/releases) · [更新日志](CHANGELOG.md)

EmbyCache（EBCache）是一款专为 Emby 设计的轻量级独立主动预缓存代理，可缓解网络波动、瞬时降速与短时断流造成的播放卡顿。

不必为了缓存能力更换播放器。继续使用你喜欢的播放器，通过 EmbyCache 连接原有服务并使用原账号登录，无需修改播放器源码。

## 核心功能

- **主动预读：** 在播放器请求之前获取后续媒体数据。
- **循环缓存：** 复用有限的滑动缓存窗口，而不是保存完整影片。
- **灵活的存储方式：** 支持纯内存缓存，以及私有临时文件与内存热缓存结合的混合模式。
- **自动恢复：** 无数据看门狗检测上游停流，从最后有效字节恢复；短时断流期间仍可消费已有缓存。
- **播放感知：** 小范围探测不会重置主播放窗口；拖动超出缓存范围时建立新窗口。
- **Android TV 后台服务：** 适配遥控器的中文界面、可选开机自启动及前台服务后台运行。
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

1. 在 [Releases](https://github.com/woosphinx/EBCache/releases) 下载 APK，安装至兼容的 Android TV 设备（Android 7.0 / API 24 或更高版本）。
2. 填写 Emby 服务器地址，或路由器上的 EmbyBond 服务地址。
3. 选择缓存容量及存储方式，默认 **512 MiB 混合缓存**。
4. 保存设置并启动服务，可按需启用开机自启动。
5. 在同一设备的播放器中填写 `http://127.0.0.1:18096`（或自定义端口），使用原账号登录。

### 电脑 / 命令行

使用 Go 1.23 或更新版本构建：

```sh
go build -o ebcache ./cmd/ebcache
./ebcache -upstream https://emby.example.com -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

Windows 下构建 `ebcache.exe` 后使用相同参数启动，也可使用带图形界面的 EmbyBond Desktop。参考 [配置示例](config.example.json)。

## 缓存协同与版本状态

- **Go 核心源码：** 0.3.2 新增本机只读缓存反馈、媒体会话标识、前向高低水位、缓存耗尽和重连计数，使兼容的本机 EmbyBond 核心可以据此调整带宽。
- **Android 安装包：** 当前文档记录的 APK 版本为 v0.3.0，0.3.2 核心更新尚未重新打包。APK 仍采用 Debug 签名和 EBCache / EmbyBond Cache 应用名，覆盖安装需使用相同签名。
- **跨设备反馈：** EmbyBond 0.6.0 已实现 [Cache Feedback Protocol v1 接收端](https://github.com/woosphinx/EmbyBond/blob/main/docs/cache-feedback-v1.md)，但当前独立 EmbyCache 源码及 Android 安装包尚无对应发送端。无需反馈协议即可正常通过 EmbyBond 转发播放。
- Desktop 使用锁定的 0.3.2 核心和额外桌面专用补丁（包括临时目录统一预算），这些并非独立 Android 版已具备的功能。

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
- 缓存容量限制针对滑动窗口，默认一个活跃媒体会话。切换会话时新旧临时文件可能短暂重叠，独立 EmbyCache 尚未实现严格的应用级全局磁盘配额。
- 开机自启动及后台存活取决于 Android 固件与系统限制。此前已有电视安装和初步播放成功反馈；更广泛的设备、断流及晚高峰验证仍待完成。
- 不提供永久下载或媒体导出功能。请遵守服务方的缓存和播放规则。

## 文档

- [Android TV 安装与构建指南](android/README.md)
- [配置、架构和状态接口](docs/technical.md)
- [全部版本更新与验证记录](CHANGELOG.md)

## 许可证

[MIT](LICENSE)。EmbyCache 是独立开源项目，与 Emby 官方无隶属或背书关系。
