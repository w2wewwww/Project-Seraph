# Android 只读资源桥接原型

该模块为共存客户端提供原包资源的只读文件描述符。它只处理资源文件，既不共享整个 `files` 目录，也不加载存档、登录信息或 Unity 缓存索引。

当前更新链路使用独立资源标签，客户端版本及程序指纹仅记录来源，不作为资源准入条件。
补充资源工具使用显式 `--resource-version`；下载工具还要求当前 catalog 和依赖图的
`--expect-catalog-sha256`、`--expect-graph-sha256`，克隆缓存 profile 工具另外要求
`--expect-copy-manifest-sha256`。版本目录、URL 和输入摘要均随实际资源生成，完整文件
SHA-256、目录 CRC、所有者及只读 FD 约束仍保留。协议细节见
[client-resource-updates.md](../docs/client-resource-updates.md)。下列真机结果为历史验收记录。

当前实现包括 Android/Linux Go daemon、固定二进制协议、C 客户端静态库与探针，以及路径/配置和真实 Unix FD 行为测试。新增的限定 I/O adapter 支持共存包文件优先、缺失资源的只读 FD 回退和直接 `fdopen`，详见 [adapter/README.md](adapter/README.md)。真实共存应用 UID 已在 SELinux Enforcing 下完成两个原包样本的 FD 验收；游戏实际资源提供器和独立缓存索引接入仍在进行。

2026-11-29 已完成的验证：

| 环境 | 实际结果 |
| --- | --- |
| Windows / Go 1.26.6 | 4 项配置、wire 和路径白名单测试通过 |
| 本机 Android 普通 shell、独立 TMPDIR fixture | 10 项通过；FIFO 创建阶段因权限返回 EACCES 而失败 1 项；缺少 C probe 跳过 1 项 |
| 本机 Android / KernelSU Root、独立 TMPDIR fixture | 11 项通过，FIFO 创建及真实非阻塞拒绝分支通过，退出码 0；仅 C 集成项因未提供 probe 跳过 |
| NDK r30 / Clang 21 | C 客户端与 probe 编译成功，使用 `-Wall -Wextra -Werror`；probe 为 ELF64 / AArch64，全部 LOAD 对齐 16 KiB，仅依赖 Android 系统库 |
| 本机 Android / KernelSU Root，独立 C probe 与 Go fixture daemon | 剩余 `TestNativeClientWithFixtureDaemon` 单项通过、退出码 0、无跳过；真实 C 客户端完成 Unity/Sound FD 读取、缺失资源及错误 daemon UID 拒绝 |
| 本机 Android 普通 shell，新增限定 I/O adapter 独立 fixture | 17 项全部通过、退出码 0；实际 FD/stdio、本地资源优先、写入隔离和失败清理通过；使用进程内合成 broker，没有访问原包或生产资源 daemon |
| 本机 Android 共存应用 0.1.1，真实 UID 10572 / SELinux Enforcing | Unity 8041 字节、Sound 13440 字节样本均返回 status 0；Root peer UID、只读普通 FD、CLOEXEC、read、seek、mmap/munmap 通过。没有写入尝试，mmap 内容尚未解引用；未将探针当作游戏加载或播放成功 |

Root 手机结果由主代理实际执行，记录为产物目录的 `android-root-tests-20261129.txt`；后续真实 C 集成结果为 `android-c-integration-20261129.txt`。合并两次独立运行，本套 12 个测试均已实际覆盖。它们使用同 UID fixture 与合成资源，没有验证克隆应用读取原包，也没有关闭 SELinux。

产物目录的 `validation-record.json` 记录手机测试上下文、日志及对应二进制 SHA-256。`build-manifest.json` 将 host 构建、Root 手机 fixture、native 集成和未完成的克隆 UID 验证分开；后续构建只有二进制 SHA 匹配时才保留已有手机验证状态。

新的 adapter 单独使用 `adapter-analysis/adapter-validation-record.json`、`adapter-build-manifest.json` 和 `android-adapter-tests-20261129.txt`。它的 17 项手机测试与上述 broker 的 12 项测试分别记录，具体范围见 adapter 文档。

真实共存 UID 验收由主代理在 0.1.1 / PID 20148 中实际执行，记录在
`E:\seraph-build-cache\android-builds\bootstrap-0.1.1\device\fd-probe-acceptance.json`。
两次样本请求均验证了跨域 FD 使用，无需新增 SELinux 规则。记录仍将 `gameBundleLoadTested`、
`gameCriSoundPlayTested` 和 `mmapContentAccessTested` 标为 false；后续版本必须保留各项验证的独立证据。

## 来源与权限

daemon 以 Root 运行，客户端保持自己的普通应用 UID。配置必须是 Root 拥有的普通文件，不能被 group/other 写入；启动时从经验证的同一个 FD 解码配置。`allowed_uid` 必须填写新离线包的确切 UID，没有通配或回退到任意调用方的选项。

从 `source_files_root` 只打开两项固定子目录：

| kind | 根目录 | 请求的相对路径 |
| --- | --- | --- |
| 1 / Unity bundle | `UnityCache/Shared` | `<32位小写十六进制缓存键>/<32位小写十六进制版本>/__data` |
| 2 / Sound | `Sound` | `<32位大写十六进制文件名>` |

目录前缀是可信配置，可以解析 Android `/storage` 的系统符号链接。它被固定为目录 FD 后，所有请求路径均逐段使用 `openat`、`O_NOFOLLOW` 和目录约束。请求不能改变根目录，不允许 `..`、绝对路径、反斜线、URL 编码路径、额外层级、`__info`、catalog 或 `_bcdb*` 文件。

资源文件以 `O_RDONLY | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK` 打开，再由 `fstat` 确认是普通文件。Unity payload 必须以 `UnityFS\0` 开头；Sound 当前支持已见的 `@UTF` 及常见的 CRI `AFS2`，其他格式明确拒绝。这是内容类型检查，不能代替客户端 catalog/bundle hash 和资源构建版本校验。

监听使用 abstract Unix socket，默认 `@seraph.resources.v1`，不创建或删除文件系统 socket。daemon 使用 `SO_PEERCRED` 检查内核提供的 peer UID；C 客户端也验证 daemon 的 UID，生产调用应期待 UID 0。客户端传入的任何 ancillary FD 都会被关闭并拒绝。每个连接只完成一次请求，带有超时和并发上限。

首次共存 APK 验证时，`allowed_uid` 必须来自已安装 `com.heavenburnsred.seraph` 的 PackageManager/ApplicationInfo UID，包含实际 Android 用户编号；不能使用原包 UID、Root 或 shell UID。准备独立 Root 所有的配置目录和 `0600` 配置文件，保持 `socket_name` 与 JNI 调用一致。以 Root 执行 `-check` 验证目录后，再启动一个指定实例。JNI 在真实新应用进程中按需请求少量样本，只读 FD 的读取、seek/mmap 和 SELinux connect/FD-use 结果需分别记录；当前 fixture 通过不替代该步骤。

## Wire v1

传输为 `AF_UNIX / SOCK_SEQPACKET`，所有整数采用 little endian。每个 request 和 response 都必须是一个完整 record，不使用 stream 分帧。成功 response 同时携带一个且仅一个 `SCM_RIGHTS` FD；失败 response 不携带 FD，size/mtime 为 0。

Request 的 16 字节 header 后紧跟 path 字节，最大 96 字节：

| 偏移 | 长度 | 字段 |
| --- | ---: | --- |
| 0 | 4 | ASCII `SRB1` |
| 4 | 2 | operation，当前只允许 1（open） |
| 6 | 2 | kind，1 或 2 |
| 8 | 2 | path 字节长度 |
| 10 | 2 | reserved，必须为 0 |
| 12 | 4 | request ID，由 response 回显 |
| 16 | path length | 原样相对路径，不做 URL 解码 |

Response 固定为 32 字节：

| 偏移 | 长度 | 字段 |
| --- | ---: | --- |
| 0 | 4 | ASCII `SRB1` |
| 4 | 2 | status |
| 6 | 2 | kind |
| 8 | 4 | request ID |
| 12 | 4 | reserved，必须为 0 |
| 16 | 8 | 文件字节数 |
| 24 | 8 | 文件 mtime，signed Unix ns |

状态值依次为：0 ok、1 invalid_request、2 unauthorized、3 unsupported_kind、4 not_found、5 invalid_resource、6 io_error、7 busy、8 unavailable。鉴权拒绝、过载或无法解析 header 时可返回 kind/ID 0。C 客户端把服务器错误映射为 errno，并关闭所有未交付的 FD。

## 加载器接入

`include/seraph_resource_client.h` 的入口为：

```c
struct seraph_resource_result resource;
if (seraph_resource_open("@seraph.resources.v1", 0,
        SERAPH_SOUND, sound_file_name, 3000, &resource) == 0) {
    /* 交给已适配的 CRI/资源读取接口，或用 pread/seek/mmap 读取。 */
    /* 资源读取完成后 close(resource.fd)。 */
}
```

客户端静态库是位置无关代码，可在 Android native 项目中使用 CMake `add_subdirectory` 并链接 `seraph_resource_client`。不要在 bootstrap 早期自动请求资源；由版本/哈希已经确认的资源提供器按需申请。收到的 FD 由客户端持有，读取结束后关闭；Root daemon 在发送后关闭自己的对应 FD。原包删除路径后，已打开的 Linux FD 仍能读取原 inode，但未来的资源请求可能缺失，因此原包更新或清缓存后要重新验证目录和资源版本，必要时重启代理。

C 客户端使用 `MSG_CMSG_CLOEXEC`，再次确认普通文件、`O_RDONLY`、尺寸和 `FD_CLOEXEC`。普通写入及 shared writable mmap 会被内核拒绝。`MAP_PRIVATE` 的内存修改只修改调用进程内存，不回写原资源。

这条 IPC 路线已在真实共存应用进程验证 abstract socket 连接、跨域 FD use、FUSE 样本的 read/seek 和 mmap/munmap；仍需验证 mmap 内容访问以及 Unity/CRI 加载接口。原包 `__info`、Addressables catalog 和 Sound 缓存状态不由 FD 协议共享；共存客户端需持有自己的可写索引，不能复制原包的 PlayerPrefs、账号或存档来补齐缓存状态。

## 构建与测试

从模块目录调用 `build.ps1`，显式提供 Go 路径和构建产物目录；可选地提供缓存路径、Android NDK 与 CMake 来构建 C 静态库和 probe。脚本临时设置并恢复自己的 Go 环境变量，不修改全局 Go 配置。二进制、测试程序和 build manifest 写入指定的产物目录。

```powershell
./build.ps1 -GoExecutable $goExe -OutputDirectory $artifactDirectory `
  -GoCacheDirectory $goCache -GoModCacheDirectory $goModCache
```

`-BuildNativeClient -NdkRoot $ndkRoot -CMakeExecutable $cmakeExe` 会构建 ARM64 / android-24 的 C 库和 probe，probe 保持 16 KiB ELF page 对齐。

Windows 上执行配置、wire 和路径白名单测试；Unix-only tests 被单独编入 Android ARM64 测试程序。后者只操作 Go test 的临时 fixture 目录，测试内容包括实际 `SCM_RIGHTS` 传递、内核 peer UID、readonly write/shared mmap 拒绝、正常 pread/seek/mmap、符号链接和 FIFO 拒绝、错误请求以及注入 FD 拒绝。运行时需提供可写 TMPDIR。

将 `SERAPH_RESOURCE_PROBE` 设置为已构建的 native probe 绝对路径后，测试程序还会启动仅访问 fixture 的同 UID daemon，执行真实 C 客户端的 Unity/Sound 读取、缺失资源和错误 daemon UID 拒绝。未设置时该项明确跳过，不把 Go wire 测试当成 C 客户端已验证。此测试不启动生产 Root 代理或访问原包。

`config.example.json` 的 `allowed_uid=-1` 有意不能启动，部署时必须生成正确的本地配置。daemon 的 `-check` 验证配置和资源根目录后退出，不监听 socket；`-help` 不读取配置或资源。[显式部署脚本](../scripts/deploy-resource-broker.py)会验证确切共存 UID，复用同配置的健康实例，并保留不确定的进程和对象。`--reuse-only` 只核验既有实例；当前没有开机自启动机制。部署与网络边界的合成检查见 [scripts/tests/README.md](../scripts/tests/README.md)。

安装时 assetpack 的复用属于后续扩展。当前协议没有任意 APK 路径、APK offset 或安装包资源请求类型；应先验证原包 AssetManager/PAD 的读取方式，再增加经过限定的接口，不能将任意 root 文件加入此代理。
