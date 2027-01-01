# 部署边界合成检查

`test_resource_cache_copy.py` 覆盖完整资源复制脚本的相对路径白名单、源根路径、
规范化清单、SHA-256 清单和克隆目录提交边界。运行命令：

```powershell
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' `
  -B -m unittest discover -s android\scripts\tests -p test_resource_cache_copy.py -v
```

在已连接的测试手机上执行 `android/scripts/copy-resource-cache.py` 时，必须传入
确切 ADB 序列号和 E: 构建缓存中的新证据目录。工具只复制原包公开的
`UnityCache`、`Sound` 和 `com.unity.addressables`；先写入克隆私有 staging，
核对文件清单和全量 SHA-256 后才换入测试包目录，并将旧克隆资源留在备份中。
原包需处于停止状态；工具不访问或复制账号、存档、`_bcdb*` 或其他内部数据。

`test_deployment_safety.py` 检查 Root broker 部署和共存 UID 网络规则的保护边界。
测试使用独立文件、进程和 filter table 模型；每个测试都封禁 `subprocess.run`，
不会执行 ADB、读取手机资源、启动 daemon 或更改实际网络规则。

从项目目录运行：

```powershell
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' `
  -B -m unittest discover -s android\scripts\tests -p test_deployment_safety.py -v
```

临时文件仅创建在 `E:\seraph-build-cache\android-deployment-tests`；清理前会核对
解析后的目标仍在该目录内。`-B` 避免在源码目录生成 Python 字节码缓存。

当前覆盖包括：

- 同配置、同二进制的健康 legacy broker 直接复用，兼容旧配置 CRLF。
- Root 日志、配置、目录的软链接、硬链接、类型、权限及属主拒绝。
- 真实 Android 16 `/data` 的 `system:system / 0771` 基线；仅这个固定祖先接受
  Root/System（UID/GID 0 或 1000），其他 UID、软链接和 other 写权限拒绝。
  `/data/adb`、`/data/adb/seraph`、broker 目录及 staging 保持确切属主、组和 `0700` 检查。
- 上传配置 SHA256 调换、复制源软链接和候选 `-check` 失败。
- 新启动失败时，只向经过 UID、exe、argv、hash、boot、start time 核验的本次 child 发 TERM；
  PID 复用、未知进程和替换过的文件会保留并写入失败记录。
- 只删除本次确认创建的 staging 对象；替换过的 backup 保留。
- IPv4/IPv6 完整预检、foreign jump/goto 引用、重复 owned OUTPUT 引用及工具错误。
- 单族 `--noflush` restore 提交模型、第二族失败仅撤销本次新增对象、删除失败保留保护规则、
  已确认删除后的基线恢复以及 COMMIT 后丢失确认时的状态保留。
- UID 的确切包名、独占映射和旧 UID 记录保留。
- 共存应用 UID 网络探针在 Unity 启动前按固定顺序检查获准 TCP 端口及本地拒绝目标；任一阶段失败立即停止。
- 完整 `/proc` daemon 扫描中，空或不可读 `exe` 仅在实际 `stat` 确认 `PF_KTHREAD`
  或 `Z` / `X` 状态时跳过；活用户进程、未知 `stat` 和缺少完整扫描标记均拒绝。

`NetworkBoundaryProbeTest.java` 是 launcher 探针的主机 fixture。使用配置的 JDK 执行：

```powershell
$fixture = Join-Path $env:TEMP 'seraph-network-boundary-fixture'
New-Item -ItemType Directory -Path $fixture -Force | Out-Null
$androidJar = 'E:\seraph-build-cache\android-toolchain\sdk\platforms\android-36\android.jar'
& 'E:\seraph-build-cache\android-toolchain\jdk\bin\javac.exe' `
  --release 8 '-Xlint:-options,all' -Werror -encoding UTF-8 -classpath $androidJar -d $fixture `
  android\launcher\src\org\seraph\offline\NetworkBoundaryProbe.java `
  android\launcher\tests\org\seraph\offline\NetworkBoundaryProbeTest.java
& 'E:\seraph-build-cache\android-toolchain\jdk\bin\java.exe' `
  -cp ($fixture + ';' + $androidJar) org.seraph.offline.NetworkBoundaryProbeTest
```

Fixture 覆盖两个本地服务端口的检查顺序、每一步失败即停以及探针操作不可用时
fail closed。官方 CDN 不在探针或 UID 防火墙规则中预探测，继续使用系统网络栈。
它不能替代手机上应用 UID 的真实 IPv4/IPv6 socket 验收；后者见
[`network-boundary-acceptance-2026-12-01.json`](../docs/network-boundary-acceptance-2026-12-01.json)。

合成事务模型不能证明手机上 `iptables-restore` / `ip6tables-restore` 的实际版本和参数行为。
新建或删除规则前，需要在手机独立 fixture 上验证该工具；已完整、健康的双族规则可只读复用。
两地址族之间没有统一原子事务，脚本记录每一族的确认与回滚结果。

两个脚本都提供 `--reuse-only`，用于实际只读复核：broker 必须已健康运行，
network 的 `install` 必须已具备完整双族边界，缺失任何对象都会拒绝创建或改变手机状态。
network 的 `status` 原本就只读，无需该参数。

数值 PID 的立即重验会缩小 TERM 前的身份竞争窗口，但不提供 pidfd 的原子身份保证。
无法确认本次 child 的身份时，脚本保留进程和部署文件，供后续人工核对。

这些检查与真实 clone UID 的资源 FD 验收、Unity/CRI 游戏加载、SELinux 跨域读取分别记录。
