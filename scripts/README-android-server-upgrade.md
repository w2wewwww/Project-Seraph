# 手机服务端自动升级

在项目目录运行：

```powershell
.\scripts\update-android-server.ps1
```

脚本自动选择唯一在线的 ADB 设备。手机需已安装 Seraph 共存客户端和 0.2.29
或更新的本地服务管理器，并允许 KernelSU Root。保持 USB 调试连接、手机解锁。
脚本使用项目的 Python、Android 工具链及现有签名密钥；构建缓存默认位于
`E:\seraph-build-cache`。

## 更新流程

1. 检查共享业务源码、Android SDK、管理器、资源代理和打包输入的指纹，读取
   已安装 APK，验证实际运行服务及文件哈希。
2. 已经一致时直接返回。只需启动当前管理器时复用它；需要新包时自动递增
   `VersionCode` 和版本名称。
3. 复用已完成独立数据库／SDK 测试且与当前源码一致的配对构建。源码或 SDK
   变化时重新执行共享构建流程，产生 Windows 和 Android 文件。
4. 打包、签名并校验手机管理器，核对旧 APK 的签名证书，拒绝不同签名或过期
   构建文件。所有构建和签名检查完成后才停止手机服务。
5. 保存旧 APK、只读存档摘要和可用的 JSON 存档导出。通过管理器的当前 STOP
   确认及独立进程／监听检查后，备份停止状态下的全部手机 PostgreSQL 数据库、
   服务配置、SDK 凭据和状态文件，并核对传输哈希和备份目录。
6. 使用覆盖安装保留应用数据，启动新管理器，核对版本、源码响应头、五个主
   服务的实际文件哈希、UID、启动参数、六字段进程身份、端口归属和 SDK 健康。
7. 比对账户、存档摘要和配置／密钥。游戏继续游玩产生的存档变化会记录在报告
   中；账户必须保留，配置和密钥必须一致。

电脑当前服务不参与手机部署。两端数据库、账户、SDK 配置、客户端和资源版本
继续独立。手机现有 master 目录保留，客户端资源更新仍使用各自的资源流程。

## 常用选项

只检查，不构建、不启停、不安装：

```powershell
.\scripts\update-android-server.ps1 -CheckOnly
```

有多个设备时指定手机：

```powershell
.\scripts\update-android-server.ps1 -Serial 791d8258
```

复用当前后端，重新打包并安装递增版本的管理器：

```powershell
.\scripts\update-android-server.ps1 -ForcePackage
```

重新运行完整构建和测试：

```powershell
.\scripts\update-android-server.ps1 -ForceBuild
```

指定已验证构建包或版本：

```powershell
.\scripts\update-android-server.ps1 -BuildDirectory <配对构建目录> -VersionCode <大于已安装版本的整数> -VersionName <X.Y.Z>
```

`-AdbPath`、`-PythonPath`、`-ToolchainRoot`、`-BuildCacheRoot`、`-KeyRoot`、
`-NativeRuntimeTar`、`-PostgresModuleRoot`、`-MasterTar` 可覆盖本机默认位置。

## 宿主更新和恢复

通常只更新业务服务，无须重启手机。KernelSU 宿主脚本发生变化时，新管理器会
明确报告 `reboot-required`。此时新 APK 和完整备份已保留，手机服务尚未就绪；
重启、解锁手机后再次运行升级脚本，可继续验证这一份安装。

如果愿意让脚本在宿主更新时重启手机，可显式指定：

```powershell
.\scripts\update-android-server.ps1 -RebootIfRequired
```

安装或启动失败时，脚本尝试停止当前服务、恢复同签名旧 APK 并启动旧服务。
回滚保留手机最新数据库，不自动回灌升级前数据库备份。这样升级期间产生的新
进度仍然保留；完整冷备份另行保存供需要时恢复。USB 断开或 Root 不可用时，
恢复结果会标记为未确认，备份和错误报告仍保留。

所有运行记录放在 `E:\seraph-build-cache\android-upgrades\<运行编号>`。`receipt.json`
记录阶段、版本、运行校验、数据比对和恢复结果；`private` 中保存旧 APK、完整
`phone-state.tar`、JSON 存档及私人摘要。项目 `state/android-server-upgrade-*.json`
指向对应设备的最新部署记录。

## 开发验证

```powershell
<Python路径> -B scripts/test-android-server-upgrade.py
```

测试使用合成设备和数据，覆盖过期命令确认、控制器退出后重试、进程身份、
备份路径、文件篡改、安装／启动失败恢复、保留最新进度、签名后文件绑定和
需要重启的状态。真实手机安装与运行结果另行记录。
