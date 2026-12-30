# EBCache Android TV 客户端（v0.4.0）

本目录包含 EBCache 的原生 Android TV 应用源码、gomobile 绑定模块和可复现构建脚本。**v0.4.0 代码、工具链和 APK 构建已完成；Android TV 设备实机验证尚未执行。**

## v0.4.0 新增

- 首页精简为播放优先：服务状态、本地播放地址、缓存容量（已用/总量）、当前前向缓存、预计缓存保护时长、EmbyBond 协同状态、播放缓存状态；新增“诊断”入口
- 设置页新增可选 **EmbyBond 协同调度** 开关、配对地址、配对码（可选）与“配对并保存凭据”；配对地址变化时清除旧凭据
- 配对凭据通过 Android Keystore AES-256-GCM 加密保存（`SecureStore.kt`），明文 token 不写 SharedPreferences、不进日志/状态
- 新增 `DiagnosticsActivity`：Android/Go 核心/Git 提交/反馈协议范围、会话 ID、媒体会话 ID、临时目录、缓存池预算明细、速率/重连/饥饿统计、协同设备 ID/端点/最近成功/错误、最近日志
- `StatusData.kt` 解析 v0.4 新增状态字段；Go 状态接口返回细分缓存状态（正常预读/缓存充足/等待上游/下游暂停/缓存饥饿/上游重连/播放已结束）
- Android `versionCode 400 / versionName 0.4.0`；`build.gradle.kts` 构建期从 `.git` 读取短提交号写入 `BuildConfig.GIT_COMMIT`
- 后台服务/Gomobile 生命周期不变：界面切换不重复创建预读或反馈任务；协同关闭时保持独立直连缓存
- 2026-12-30 Android TV 实机修复：设置页所有输入框（含配对地址、配对码）显式绑定点击监听，按遥控器确认键请求焦点并弹出输入法；修复此前确认键被焦点导航跳到“停止服务”的问题

## v0.3.0 已具备

- **极简中文电视界面**（Kotlin 原生 View/XML，无 WebView、无广告、无账号、无统计 SDK、无 AndroidX）
  - 主界面：服务状态、上游连接状态、上游服务器地址、本地代理地址、当前缓存占用（已使用缓存 / 总缓存容量）、当前下载速度（上游/交付）、连续有效前向缓存量、预计缓存保护时间、**当前播放是否使用缓存 / 原因**、**上游重连次数**、启动/停止服务、设置入口
  - v0.3.0 按 Go 核心返回的 `cacheState` 显示中文状态：服务未启动 / 等待播放 / 缓存建立中 / 缓存加速中 / 缓存充足 / 上游异常使用已有缓存 / 上游重新连接中 / 当前播放未使用缓存（并显示原因）
  - 状态每秒刷新一次；`estimatedProtectionSeconds` 为 `null` 时如实显示“未知（码率未知）”
  - 设置页：上游地址、本地监听端口（仅绑定 `127.0.0.1`）、缓存容量（128/256/512/1024/2048 MiB，默认 512）、缓存方式（混合缓存推荐 / 内存缓存）、开机自动启动、服务启动/停止、清理缓存、保存/返回
  - 遥控器方向键导航；按钮/输入框具有高对比焦点态；启动后自动聚焦主按钮
- **后台服务**
  - `EbCacheService` 前台服务（`foregroundServiceType="specialUse"`，Manifest 中声明 `PROPERTY_SPECIAL_USE_FGS_SUBTYPE` 说明用途；不伪造 `mediaPlayback`）
  - 退出界面后服务继续运行（`START_STICKY`，不因任务移除停止）；用户点“停止服务”时同步调用 Go `Stop()` 完整释放监听、预读任务和缓存
  - Android 13+ 通知权限按需申请；通知仅显示本地地址、缓存占用与下载速度
  - 启动失败（例如端口被占用、上游为空）停止前台服务并在界面显示中文错误
- **开机自动启动**
  - `BootReceiver` 监听 `BOOT_COMPLETED` 与 `MY_PACKAGE_REPLACED`，仅在用户开启“开机自动启动”且已填上游时尝试启动
  - Android 12+/厂商 ROM 拦截后台启动时不会绕过限制：记录待启动标记，用户下次打开应用时由主界面重试启动
- **存储与配置**
  - 混合缓存临时目录固定使用应用私有 `cacheDir/ebcache`，不申请存储权限，不使用公共下载目录
  - 配置仅保存上游地址、端口、缓存参数和开关；不保存 Emby 账号、密码、Token
  - 应用允许备份关闭（`allowBackup=false`）
- **Go 核心绑定**
  - `android/bind/` 是独立 Go module（`ebcache-android-bind`），仅通过 `ebcache/mobile` 调用 `Start/Stop/StatusJSON/DefaultConfigJSON/Version`
  - `gomobile bind` 生成 `com.ebcache.ebcachetv.Ebcachetv`，原生库包含 `arm64-v8a` 与 `armeabi-v7a`；v0.3.0 绑定包含看门狗、并发安全与状态机整改

## 目录结构

```
android/
├── bind/                         gomobile 绑定 module（独立 go.mod，不污染核心 go.mod）
├── app/
│   ├── build.gradle.kts          AGP 8.7.3 / Kotlin 2.0.21 / compileSdk 35 / minSdk 24 / versionCode 400
│   └── src/
│       ├── main/
│       │   ├── AndroidManifest.xml
│       │   ├── java/com/ebcache/tv/
│       │   │   ├── MainActivity.kt
│       │   │   ├── SettingsActivity.kt
│       │   │   ├── DiagnosticsActivity.kt
│       │   │   ├── EbCacheService.kt
│       │   │   ├── BootReceiver.kt
│       │   │   ├── Prefs.kt
│       │   │   ├── SecureStore.kt
│       │   │   ├── ServiceControl.kt
│       │   │   ├── StatusData.kt
│       │   │   └── UiFormat.kt
│       │   └── res/              布局、选择器、字符串、图标、TV banner
│       └── test/                 JVM 单元测试（StatusData/UiFormat）
├── scripts/build.ps1             一键绑定 + 单元测试 + 构建 APK + 复制到 dist/
├── gradlew / gradlew.bat         Gradle 8.10.2 wrapper
├── settings.gradle.kts / build.gradle.kts / gradle.properties
└── README.md
```

## 工具链（已在本机补齐）

| 工具 | 版本 | 本机状态 |
| --- | --- | --- |
| Temurin JDK | 17.0.21.1+2 | 已安装于工程目录之外（未提交） |
| Android SDK Platform-Tools | 37.0.4 | 已安装（含 `adb`） |
| Android SDK Build-Tools | 35.0.0 | 已安装（含 `aapt`、`apksigner`） |
| Android SDK Platform | android-35 | 已安装 |
| Android NDK | r27c（27.2.12479018） | 已安装 |
| Gradle | 8.10.2 | 通过 `gradlew.bat` 自动下载/缓存 |
| Android Gradle Plugin | 8.7.3 | 从阿里云 Google Maven 镜像解析 |
| Kotlin | 2.0.21 | 从 Maven 镜像解析 |
| Go 核心 | 1.23.6 | 工程 `go.mod` 保持 `go 1.23`、零第三方依赖 |
| gomobile / x/mobile | `golang.org/x/mobile@v0.0.0-20261210021432-8278c22f72ca` | 已安装；绑定 module 使用 Go 1.26 toolchain（Go 自动切换） |

> 工具链安装在工程目录之外，不提交到 Git。Maven 仓库已在 `settings.gradle.kts` 中优先使用阿里云镜像（Google / Gradle Plugin / Public），因为本机网络无法直接连接 `dl.google.com`；Android SDK 包从腾讯云镜像获取并校验了 SHA-1。其他网络可直接使用官方源。

## 从零复现构建

1. 安装 JDK 17，设置 `JAVA_HOME`。
2. 安装 Android SDK（`platform-tools`、`build-tools;35.0.0`、`platforms;android-35`）与 NDK r27c（`27.2.12479018`），设置 `ANDROID_HOME`、`ANDROID_NDK_HOME`，并接受 SDK 许可。
3. 安装 gomobile：`go install golang.org/x/mobile/cmd/gomobile@latest` 与 `go install golang.org/x/mobile/cmd/gobind@latest`；确保 `%GOPATH%\bin` 在 PATH 中。
4. 在工程根目录执行：

```powershell
# 如路径含空格，脚本会自动尝试 8.3 短路径；无法缩短时会提示使用 subst
$env:JAVA_HOME="<JDK17路径>"
$env:ANDROID_HOME="<Android SDK路径>"
$env:ANDROID_NDK_HOME="<NDK r27c路径>"
$env:Path="<Go bin>;<GOPATH>\bin;$env:Path"

powershell -ExecutionPolicy Bypass -File android\scripts\build.ps1
```

脚本依次执行：

1. `gomobile bind -target "android/arm64,android/arm" -androidapi 24 -javapkg com.ebcache -o app/libs/ebcache.aar .`（在 `android/bind`）
2. `gradlew.bat testDebugUnitTest assembleDebug --no-daemon`
3. 复制 APK 到 `dist/EBCache-v0.4.0-debug.apk`

可选参数：`-SkipBind`、`-SkipTests`、`-Variant release`、`-NoCopy`。Release 当前未配置正式签名，输出为 `app-release-unsigned.apk`，不用于直接安装；Android TV 实机验证使用 debug 签名 APK（`apksigner verify` 已通过 v2 签名验证）。

也可以手动执行：

```powershell
cd android\bind
gomobile bind -target "android/arm64,android/arm" -androidapi 24 -javapkg com.ebcache -o ..\app\libs\ebcache.aar .
cd ..
.\gradlew.bat testDebugUnitTest assembleDebug --no-daemon
```

> Windows 下如果 JDK/SDK/NDK/项目路径包含空格，`gomobile` 调用的 NDK 编译器可能因路径空格解析失败；`build.ps1` 会自动改用 8.3 短路径，手动执行时请先把工具链放到无空格路径或用 `subst` 映射盘符。

## 构建与静态验证结果（2026-12-29，v0.4.0，未实机）

| 验证项 | 结果 |
| --- | --- |
| `gomobile bind`（arm64 + armv7，API 24+） | 成功生成 AAR，含 `arm64-v8a/libgojni.so`、`armeabi-v7a/libgojni.so` 以及 v0.4 导出方法 `version/defaultConfigJSON/start/stop/statusJSON/supportedFeedbackProtocols/newDeviceID/pair` |
| JVM 单元测试 `testDebugUnitTest` | 7 项全部通过（`UiFormatTest` 4 项、`StatusDataTest` 3 项） |
| `assembleDebug` | 成功构建（`BUILD SUCCESSFUL`），产物 `dist/EBCache-v0.4.0-debug.apk`：43,294,840 字节，SHA-256 `22A1655CEAE5063C1E88795A950FC4F79D9FFCAF6927B0727AA335AD6C3651A1`（debug 签名，仅用于实机验证；2026-12-30 输入法修复提交 `c45f2ba` 嵌入 `BuildConfig.GIT_COMMIT`） |
| `aapt dump badging` | 包名 `com.ebcache.tv`，versionName `0.4.0`（versionCode 400），minSdk 24，targetSdk 35，原生架构 `arm64-v8a`、`armeabi-v7a`，Leanback 启动 Activity |
| `apksigner verify` | 通过（APK Signature Scheme v2，Android Debug 证书） |
| 合并后 Manifest | `EbCacheService` 为 `specialUse` 前台服务并含用途 property；`SettingsActivity`/`DiagnosticsActivity`/`EbCacheService` 不导出；`BootReceiver` 仅监听 BOOT_COMPLETED/MY_PACKAGE_REPLACED |
| Go 核心回归 | `gofmt -l` 无输出；`go vet ./...` 通过；`go test -count=1 -timeout=120s ./...` 全量通过（约 79 秒，含 v0.4 有限验证测试） |
| Lint | v0.4 本轮未重跑 `lintDebug`；构建仅余 2 个弃用告警（旧通知构造与 `onBackPressed`） |

**未验证内容**：真实 Android TV 运行时行为、遥控器焦点实际观感、Go 核心在 ARM 设备上的运行、前台服务在 Android TV 系统上的后台保活与开机自启、休眠唤醒后的网络恢复、v0.4 新首页/设置/诊断页与配对流程、真实 Emby/EmbyBond 播放联调。这些必须在 Android TV 实机上完成。

## 任务书 Android TV 实机 8 项验证（待执行）

1. 安装并启动 EBCache APK，确认应用正常打开、无崩溃。
2. 在设置中配置现有 EmbyBond 路由器地址与本地端口，确认服务启动成功。
3. 在播放器中登录、浏览媒体库并开始播放视频。
4. 观察连续前向缓存增长（`contiguousForwardBytes` / 状态页“连续有效前向缓存量”），确认缓存确实建立。
5. 模拟上游短时中断（断开上游或暂停 EmbyBond），确认播放器继续读取已有缓存而不中断。
6. 恢复上游后确认缓存重新增长、重连计数与状态恢复正常。
7. 拖动进度条执行缓存内/缓存外 Seek，确认播放恢复且字节正确。
8. 退出播放器后确认缓存任务停止、会话/内存释放、无持续上游流量。

### 操作步骤

1. 确认 Android TV 设备与电脑同一局域网，开启电视“开发者选项 / USB 调试 / 网络调试（ADB）”（不同 Android TV 固件路径可能不同）。
2. 连接并安装：

```powershell
adb connect <电视IP>:5555
adb devices
adb install -r dist\EBCache-v0.4.0-debug.apk
```

3. 在电视桌面找到 **EmbyBond Cache**（或 `adb shell monkey -p com.ebcache.tv 1`）打开应用。
4. 进入“设置”：填写上游地址（如 `http://<EmbyBond或Emby地址>:8096`）、确认端口 `18096`、缓存容量/方式、按需开启“开机自动启动”，保存并启动服务。
5. 回到主界面确认：服务状态“运行中”，本地代理地址 `http://127.0.0.1:18096`；上游显示“未连接（等待播放）”属正常。
6. 在 Emby 播放器中把服务器地址改为 `http://127.0.0.1:18096`，账号密码不变，验证登录、浏览、搜索、播放、字幕、进度同步。
7. 按上方 8 项验收逐项记录结果；状态页的“当前播放是否使用缓存”应与实际播放/缓存行为一致，不能把“能正常播放”误判为缓存生效。
8. 额外电视端检查：退出界面后服务仍在运行；从最近任务移除应用后服务保持；重启电视验证开机自启动（若被系统限制，打开应用确认是否重试启动）；电视休眠唤醒后再次播放是否恢复；用 `adb logcat -s AndroidRuntime:E` 检查崩溃。

电视实机验证不要求连续播放数小时；优先可控短视频/测试媒体，单项默认执行一次，超时明确，失败最多额外复测两次。

## 已知限制

- 未实机验证前，不声称 APK 已在 Android TV 上运行成功。
- 码率/缓存保护时间目前仍为 `null`（界面显示“未知（码率未知）”），未伪造估算。
- Debug 签名仅用于验证；正式分发前需另建发布签名并妥善保管密钥（密钥不得提交 Git）。
- 前台服务采用诚实的 `specialUse` 类型；部分厂商 ROM 可能仍限制后台或开机启动，应用只做 `START_STICKY`、开机广播与打开应用后重试，不做绕过系统限制的行为。