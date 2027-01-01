# 客户端更新后的自动适配

Steam 更新客户端后，正常退出游戏，双击桌面的 `update-private.cmd`。实现位于项目的
`scripts/update-private.ps1`，桌面 PowerShell 文件只负责转发参数。

默认流程：检查当前客户端 → 恢复中断事务 → 切回本地模式并确认服务 → 必要时采集
dump、生成 Interop → 修复部署 → 从官服日志及已提交记录发现热更新，核对公开 CDN →
校验及部署主数据 → 同步隔离目录的 catalog 和客户端资源版本 →
启动一次隐藏的本地测试客户端，核实插件加载、本地 API/支付重定向及实际资源版本后退出 →
原子写入成功记录。

## 可以单独运行的模式

```powershell
# 检查计划，不写配置、缓存、日志或成功记录。
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\update-private.ps1 -CheckOnly

# 游戏可以继续运行；准备当前已采集构建的生成物和主数据缓存。
# 不部署 DLL、不切换模式、不重启服务，也不记为更新成功。
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\update-private.ps1 -PrepareOnly

# 无人值守运行时，可以等待用户正常退出游戏；不会强制终止用户的游戏。
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\update-private.ps1 -WaitForExitSeconds 3600
```

带参数运行桌面 `.cmd` 不会 `pause`，会保留脚本退出码：0 为完成或检测/准备完成，
4 为需要正常退出游戏，其余失败为 1。`-Force` 重新生成 Interop 和解码主数据，
仍不绕过游戏占用或奖励完整性检查。`-SkipMasterData` 会明确记下主数据未更新。

## 版本和缓存

安装包版本来自 `HeavenBurnsRed_Data/StreamingAssets/aa/settings.json`。实际资源版本还会
读取官服目录的 `Player.log`、`Player-prev.log` 中最后一组 `UpdateAssetHash` /
`UpdateAssetVersion`，以及当前客户端已核实的 `clientpatch/resource-version.json`。
按版本数值选择最高已知版本，避免把热更新误判成安装包版本。私服测试日志不参与发现。
同一版本可能发布不同 catalog，脚本会把安装包、本地已下载的 catalog 和上次校验记录
作为候选，在该版本的公开 CDN 上核对其 `.hash`、catalog 内容 MD5 和更新时间。
已安装 catalog 无法核实时，不会退回较旧 catalog。

catalog 还没写入磁盘时，官服日志中的 catalog 身份也能用于从 CDN 拉取；已知新版本
核实失败会报错，不会退回旧资源并报告成功。若安装包、官服日志、缓存和已提交记录都
没有新 catalog 的身份，需要先正常启动更新客户端，或传入 `-AssetVersion` 和 `-CatalogId`。
公开 CDN 没有可枚举的 catalog 清单。
脚本无需官服账号认证，也不会为了发现版本自动登录官服。

当前 dump 指纹、生成物和部署分别判断；缺失加载入口、运行库或部署辅助脚本只修复部署。
旧的已验证生成物可补建清单，无需重新采集。dump 和 Interop 还记录完整客户端 DLL 的
SHA256，拒绝只改动前 4 MiB 之后内容的补丁误用旧缓存。所有 Interop DLL 校验文件集合、大小和 SHA256。
运行库以项目保留的 `clientpatch-runtime.json` 校验；跨 Unity 主版本需先准备经过验证的运行库。

主数据缓存同时核对当前构建、schema 内容、解码器、catalog 修订和完整表集合。
首次完整行数验证后保存 `_master-files.json`，后续逐表复核 SHA256，减少重复解析。
原样保留的旧格式二进制会独立计数；当前为 356 张 JSON 和 1 张旧格式二进制。
数据完全一致时，不重复下载、解码、创建数据库快照或重启服务。

已核实的 catalog 同步到当前隔离 profile 的 `com.unity.addressables`，并在游戏目录的
`clientpatch/resources/` 保留按内容 SHA256 命名的副本，最后提交资源版本记录。
加载器使用该记录上报实际资源版本，程序版本仍来自安装包；profile、完整客户端 DLL、
settings 或 catalog 哈希不匹配时拒绝旧记录。此功能需要本次修复后的加载器。
完整更新的启动检查同时要求版本上报成功和客户端日志实际采用该版本及 catalog。

## 失败与恢复

- `state/update-private-run.json`：本次阶段、结果、错误及日志目录；失败不覆盖旧成功记录。
- `state/update-private.json`：仅在当前文件及本次真实启动均通过后更新。
- `logs/update-private/<run-id>/`：完整输出、下载结果和启动验证证据。
- 临时 dump 配置有原字节备份；中断后仅恢复仍与临时配置完全一致的文件，保留用户之后的编辑。
- 测试游戏进程记录 PID、启动时间、可执行文件及拥有者；不按进程名批量结束游戏。
  游戏保护导致常规路径查询不可用时，通过 Windows 受限查询读取真实路径，仍同时核对启动时间。
  清理失败会保存本次失败报告、保留拥有者记录并释放启动锁，供下次恢复。
- 支付包装库超过启动轮询时间还未加载时保持等待，DLL 加载观察仍有效；缺失导出、挂钩失败或
  挂钩前已初始化仍会报错。启动验证不接受失败状态之后的重写作为成功。
- 成功记录同时保留实际加载器 SHA256；切换恢复出的加载器必须与项目安装源一致。
- `state/masterdata-promotion.json`：目录提升事务。提升或服务启动失败会自动恢复旧主数据，
  再尝试恢复本地服务；持续服务故障会保留恢复记录，下次运行继续恢复。

完整更新仍会保留数据库快照。自动回滚主数据目录不自动回滚数据库。
Offline Helper 0.1.6 起取消固定客户端指纹限制，游戏更新后继续按已有功能设置加载辅助接口；本地离线环境与各功能接口检查仍保持有效。

主数据体检使用与当前服务端一致的奖励类别：卡牌、街机技能、赛季积分和主页背景
均校验对应 Master 表中的引用，真实缺项仍阻止提升。检查器源码或二进制 SHA256
与构建记录不匹配时，脚本使用项目内的 Go 自动重建；构建失败保留原检查器。

## 回归检查

以下检查使用隔离文件、模拟故障及专用测试子进程；支持 PowerShell 5.1 和 7：

```powershell
.\tools\interopgen\test-client-build.ps1
.\tools\masterdecode\test-masterdecode-report.ps1
.\scripts\test-update-automation.ps1
```

涵盖旧构建拒绝、缺失或损坏 DLL、schema/解码器/catalog 变化、并发、中断配置恢复、
代理失败转直连、下载完整性失败、目录提升中断及服务启动失败后的回滚与恢复，
以及受限进程路径查询、清理或报告写入失败时释放锁、慢加载、错误目标和真实重定向失败。
热更新回归还覆盖 catalog 未落盘、日志轮换、数值版本排序、拒绝降级、隔离目录同步和
catalog 被修改时保留旧资源记录。加载器测试核实资源版本与程序版本分离及失效记录拒绝。
