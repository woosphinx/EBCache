# EmbyCache

**选择你喜欢的播放器，缓存交给 EmbyCache。**

[English](README.md) · [下载安装](https://github.com/woosphinx/EBCache/releases/latest) · [更新日志](CHANGELOG.md) · [许可证](LICENSE)

EmbyCache 是一款专为 Emby 设计的轻量级、独立运行的主动预缓存代理。它通过提前缓存即将播放的媒体数据，缓解网络波动、瞬时降速和短时断流造成的播放卡顿，提升流媒体播放稳定性。

不同于依赖播放器自身的缓存能力，EmbyCache 在 Emby 服务器与播放器之间建立独立的缓存层，让用户可以根据界面设计、操作体验、搜索功能和播放体验自由选择播放器，不必仅仅为了缓存功能而更换客户端。

无需修改播放器源码，只需让兼容的 Emby 播放器通过 EmbyCache 连接原有服务，并使用原账号登录。

## 核心功能

- **主动预读**：在播放器请求之前获取后续媒体数据。
- **自定义循环缓存**：播放过程中循环复用有限的缓存窗口，不永久保存完整影片。
- **内存与混合缓存**：支持纯内存模式，或内存与私有临时文件相结合的模式。
- **改善播放稳定性**：短时上游连接中断时，继续交付已有有效缓存。
- **自动断点重连**：检测异常停流，从最后有效缓存字节恢复拉取。
- **独立于播放器**：保留喜欢的兼容 Emby 客户端及其原有操作体验。
- **支持 Android TV**：使用前台服务在后台运行，支持可选开机自启动。
- **本地运行与隐私保护**：无需云服务、独立账号系统或统计 SDK；Android 设置不保存 Emby 登录密码。

## 工作原理

```mermaid
flowchart LR
    A["Emby 服务器"] --> B["EmbyCache"]
    B <--> C["本地循环缓存"]
    B --> D["你喜欢的播放器"]
```

EmbyCache 转发 Emby API 请求，同时将符合条件的媒体流主动预读至本地滑动缓存。上游连接异常时，播放器可以继续消耗已有数据，EmbyCache 则尝试重新建立连接。缓存无法凭空创造带宽；若长期下载速度低于媒体码率，缓存仍会耗尽。

## 快速开始

### Android TV

1. [下载最新 APK](https://github.com/woosphinx/EBCache/releases/latest)，安装到电视或兼容的 Android TV 盒子。
2. 打开应用，填写 Emby 服务器地址及端口（也可填写 EmbyBond 服务地址）。
3. 选择缓存容量和存储方式，默认 **512 MiB 混合缓存**。
4. 保存设置并启动服务，可按需开启开机自启动。
5. 在同一设备的 Emby 播放器中填写 `http://127.0.0.1:18096`（或自定义端口），使用原 Emby 账号登录。

当前发布包及应用仍使用 EBCache / EmbyBond Cache 名称，界面为中文。当前 APK 为 Debug 签名，覆盖更新需使用相同签名。

### 电脑 / 命令行

使用 Go 1.23 或更新版本自行构建：

```bash
go build -o ebcache ./cmd/ebcache
./ebcache -upstream http://emby.example.com:8096 -listen 127.0.0.1:18096 -cache-mib 512 -mode hybrid
```

Windows 下使用 `go build -o ebcache.exe ./cmd/ebcache` 构建，再使用相同参数运行 `.\ebcache.exe`。将示例地址换为你的真实服务器，也可使用 [配置示例](config.example.json)。默认只监听回环地址，供同设备播放器访问。

## 与 EmbyBond 搭配使用

EmbyCache 可完全独立运行，无需安装 [EmbyBond](https://github.com/woosphinx/EmbyBond)。

如果需要多线路带宽聚合，只需将 EmbyBond 的服务地址填入 EmbyCache 的上游设置。

- **EmbyBond**：整合多线路带宽。
- **EmbyCache**：主动预读，改善播放稳定性。

两者各自独立、可选配合，无需专用通信协议。当前版本尚未实现缓存水位与带宽调度的深度联动。

## 兼容性与限制

- 主动缓存要求媒体支持稳定的 HTTP 字节范围请求。HLS、DASH、直播、字幕以及不支持的 Range 或条件范围请求继续透传，不启用主动缓存。
- 当前缓存按窗口限制容量，默认单会话。切换会话时新旧临时文件可能短暂重叠，尚未实现严格的应用全局磁盘配额。
- 开机自启动及后台存活取决于电视系统及其后台服务限制。
- 当前发布版本为 **v0.3.0**。Linux Race 检测已通过，维护者反馈电视安装与初步播放正常；完整设备验证及夜间高峰、断流验证仍待完成。
- EmbyCache 是临时播放缓存工具，不提供永久下载或媒体导出功能。请遵守媒体服务方关于播放及缓存的使用规则。

## 文档

- [Android TV 安装与构建说明](android/README.md)
- [配置、架构与状态接口](docs/technical.md)
- [全部版本更新日志及验证记录](CHANGELOG.md)

## 设计理念

缓存能力不应该决定你必须使用哪一款播放器。EmbyCache 不追求成为一个大而全的媒体播放器或通用代理平台，而是专注做好一件事：让流媒体播放更稳定。

**选择你喜欢的播放器，缓存交给 EmbyCache。**

## 许可证

[MIT](LICENSE)。EmbyCache 是独立开源项目，与 Emby 官方无隶属或背书关系。
