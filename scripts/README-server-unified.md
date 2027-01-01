# 安卓与 Steam 服务端统一更新

服务端业务源码统一放在 `upstream/lilypad-lilypad-v0.2.0`。抽卡、礼包、票券、
付费石英、阶梯价格、PT／量表、存档和补偿接口都从这里构建。`_updates` 中的
源码与旧二进制是历史备份，构建脚本不再接受它们作为输入。

Android 继续使用 `android/server-kit/internal/sdkgateway` 的 SDK 适配层。
它负责 HMAC／RSA 签名、设备身份、迁移、商品 ID、月费目录和历史分页。
Steam 使用共享服务端内现有的平台接口。两端保留各自的配置、数据库、账户、
资源版本和客户端加载器；统一源码不会同步或覆盖存档。

## 日常更新

在项目目录运行：

```powershell
./scripts/update-server.ps1
```

脚本先检查共享源码指纹、当前执行文件和真实就绪响应。已经一致时直接返回。
源码变化时先运行源码检查、vet、build、独立临时 PostgreSQL 的完整 race 测试和
Android SDK 网关测试，再从同一份源码生成 Windows 与 Android ARM64 两套文件。
它只部署电脑服务；部署前保存旧文件并核对进程身份，新服务校验失败时恢复旧版。
临时测试数据库由本次构建创建并清理，不使用生产数据库运行测试。

桌面 `update-private` 的资源更新入口也会调用这个服务端更新流程。旧的
`deploy-wishfix`、`deploy-slotfix` 等服务端部署入口转发到同一流程。

只查看状态：

```powershell
./scripts/update-server.ps1 -CheckOnly
```

## 构建并打包手机管理器

手机日常升级可直接运行：

```powershell
./scripts/update-android-server.ps1
```

脚本完成共享构建选择、管理器版本递增、打包签名、旧 APK 与手机数据库备份、
停止确认、覆盖安装、启动和实际文件／存档验证。已经一致时直接返回。
`-CheckOnly` 只检查，`-ForcePackage` 强制重新打包安装，`-ForceBuild` 重新执行
完整构建及独立数据库测试。它只部署手机；电脑当前服务保持独立。
详细参数、宿主重启和恢复行为见 [手机升级说明](README-android-server-upgrade.md)。

手工构建或调试时，可显式指定新的输出目录和版本：

```powershell
./scripts/build-server.ps1 -OutputRoot <新的构建目录> -Version <服务端版本>
./android/manager/build.ps1 -ToolchainRoot <Android工具链目录> -OutputRoot <新的APK目录> -VersionCode <递增版本号> -VersionName <管理器版本> -ServerBundle <构建目录>/android-arm64
./android/manager/verify-build.ps1 -Apk <APK目录>/signed/seraph-manager.apk -ToolchainRoot <Android工具链目录>
```

管理器打包必须明确指定版本和 Android bundle，拒绝旧 bundle、源码指纹不一致、
SDK 适配层过期或执行文件被修改的情况。APK 同时保存服务端指纹、文件校验值和
依赖许可证，并根据实际构建输入生成资源刷新标记。

升级手机时先用管理器停止本地服务，确认停止完成，再安装签名一致的新管理器并
启动服务。手机配置、SDK 凭据、数据库及已安装客户端保持独立。安装成功与实际
服务运行是两项检查；须核对新服务就绪状态和执行文件身份。

礼包／抽卡的历史补偿接口保留在统一源码中，需要明确的原交易证据才能调用。
普通构建、部署、启动和资源更新不会自动执行补偿，也不会重置石英或重复发放奖励。
