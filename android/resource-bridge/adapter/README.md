# 共存客户端资源 I/O adapter

该静态库为后续游戏资源接入提供限定范围的文件 I/O 适配。它没有安装 hook，也没有修改资源桥接协议。调用方必须先通过共存包、签名、客户端版本及原生库指纹校验，再传入从 Android Context 得到的实际共存包资源根目录。

`seraph_resource_io_adapter` 已使用 NDK r30 / Clang 21 编译为 ARM64 位置无关静态库。独立 fixture 程序包含 17 项测试，并且全部三个 ELF LOAD 对齐为 16 KiB。2026-11-29 主代理在实际手机的普通 Android shell 中执行全部 17 项，全部通过、退出码 0；对应二进制 SHA-256 为 `de44176743664f26a3a545f9177eaddcc11be543a93dc9ee7cab04f8a6ea2088`。Clang 静态分析零诊断，并完成一次独立的路径/FD 边界代码复核。

实际日志为产物目录的 `android-adapter-tests-20261129.txt`，`adapter-validation-record.json` 记录日志 hash、二进制 hash 和执行范围。这次使用进程内 fixture broker 回调及合成资源，验证了实际 Android FD/stdio 行为；没有联系已部署的生产资源 daemon。编译成功和 fixture 通过均不能证明游戏已经加载原包资源。

## 接入行为

所有操作先调用共存包原有 I/O。只有原调用返回 `ENOENT`、路径精确匹配下表、操作为支持的纯读取时，才向只读 broker 请求 FD。共存包本地文件因此优先于共享源，后续新下载资源仍可保存在自己的目录中。

| 资源类型 | 精确匹配的共存包路径 |
| --- | --- |
| Sound | `<clone_files_root>/Sound/<32 位大写十六进制文件名>` |
| Unity bundle | `<clone_files_root>/UnityCache/Shared/<32 位小写 cache key>/<32 位小写 version>/__data` |

根目录必须是词法规范的绝对路径，以 `/Android/data/com.heavenburnsred.seraph/files` 结束，没有末尾斜线。它只能匹配一个已核实的实际前缀，不进行 `realpath`、大小写转换、路径解码或别名推断。原包根目录不能用于初始化 adapter。`__info`、catalog、DeltaComm、存档和其他路径交给原有 clone I/O。

| 操作 | 可触发共享读取的条件 | FD 的最终归属 |
| --- | --- | --- |
| `open` | `O_RDONLY`，可带 `O_CLOEXEC`、`O_NOFOLLOW`、`O_NONBLOCK`、`O_NOCTTY`、`O_LARGEFILE` | 返回 FD，由正常调用方 `close` |
| `fopen` | `r`、`rb`、`re`、`rbe`、`reb` | 直接 `fdopen`，由正常调用方 `fclose` |
| `stat` / `lstat` | 普通的缺失资源查询 | `fstat` 后立即关闭临时 FD |
| `access` | `F_OK` 或 `R_OK` | 验证后立即关闭临时 FD |

创建、截断、追加、更新模式、`O_PATH`、目录查询、写入/执行权限查询及其他不支持的 flags/modes 不会请求共享源。`EACCES`、`EPERM`、`ELOOP`、`ENOTDIR`、`EMFILE` 等原 I/O 错误保持原样；broker 的鉴权、超时、缺失和协议错误通过 `errno` 返回。

broker FD 交付前再次核对 `O_RDONLY`、排除 `O_PATH`、普通文件、size，并确保 `FD_CLOEXEC`。失败路径关闭未交付的 FD；`fdopen` 失败也会关闭 FD，并保留其错误。`stat` 元数据来自实际 `fstat`，可用于资源类型、尺寸和时间查询，不能据此推断源文件可写。

## 使用方式

在独立 native 项目中通过 CMake 引入本目录的父项目，再链接 `seraph_resource_io_adapter`；它会传递依赖 `seraph_resource_client`。集成时保存对应原生模块的真实函数入口，构造 `seraph_resource_io_ops`；所有 callbacks 都必须存在，并且不能重新进入同一个 hook。

```c
struct seraph_resource_io_adapter adapter;
struct seraph_resource_io_config config = {
    .clone_files_root = verified_external_files_root,
    .socket_name = "@seraph.resources.v1",
    .expected_daemon_uid = 0,
    .timeout_ms = 3000
};
/* saved_originals comes from the version-gated native integration. */
if (seraph_resource_io_init(&adapter, &config, &saved_originals, NULL) == 0) {
    /* Called by a scoped fopen wrapper when the game asks for this path. */
    FILE *stream = seraph_resource_io_fopen(&adapter, requested_path, "rb");
    /* Normal fread/fseek/fclose now consume the received FD directly. */
}
```

`NULL real_ops` 使用本库的普通 libc wrappers，适合独立调用；它不适合已经全局拦截 libc 的集成。`NULL broker` 使用现有的双向 UID 验证 SCM_RIGHTS 客户端，并强制期待 Root daemon UID 0。非空 broker callback 用于合成 fixture，或包装现有客户端以记录已匹配资源的按需请求；它必须遵守 FD 与 errno 约定。adapter 初始化时复制根目录、socket 名称和 callback 表；之后不修改状态，callback context 的生命周期及线程安全由调用方负责。

不能把 `/proc/self/fd/N` 当作绕过 Android 权限的普通文件路径重新 `open`：重新打开可能再次进行 DAC/SELinux 检查。也不能把 POSIX FD 直接强制转换为 IL2CPP `FileStream` / `SafeFileHandle` 的 `IntPtr`；metadata 中存在构造函数并不证明内部 MonoIO handle 的 ABI。限定原有 native 文件接口可保留上层包装对象正常的生命周期。

## 实际客户端的静态证据与索引问题

研究输入是 6.13.0 ARM64 split APK 及其 metadata/native libraries，所有结果为只读分析，产物保存在 E 盘 `android-resource-bridge/adapter-analysis`。当前证据：

| 模块 | 已确认的导入或类型 |
| --- | --- |
| `libcri_ware_unity.so` | `fopen`、`fdopen`、`stat`、`fstat`；导出 `criFsBinder_BindFile` / `BindFileSection` 等，未找到 `criFs_SetIoInterface` 导出 |
| `libunity.so` | `open`、`fopen`、`fdopen`、`stat`、`lstat`、`access`，以及 read/pread/mmap/seek；`UnityCache`、`Shared`、`__info`、`__data` literals |
| `libil2cpp.so` | `open`、`fopen`、`stat`、`lstat`、`access`；可覆盖候选高层文件存在性与 FileStream 底层 I/O，但尚未观察实际资源调用 |
| Unity Addressables metadata | `AssetBundleResource`、`UnityWebRequestAssetBundle`、`AssetBundleRequestOptions`；应用 `TempestAssetBundleProvider` 还包含 AssetPack provider |
| Sound metadata | `LocalCachedAssetsManager.ExistsLocalCache(address, fileHash)`、`GetLocalCacheHash`、`NeedUpdate`、`GetLocalCacheFilePath`；CueSheet metadata 含 acb/awb address、fileHash、fileSize |

Unity 的 `__info` 字符串通过 `R_AARCH64_RELATIVE` 指向单独的全局字符串对象，静态引用位于 `0x8959a0`、`0x896230`、`0x898ed8`。代码包含换行分割、数值/文件列表读取、时间更新和文件写入路径。`__data` 使用另一个对象及读取路径。这里的 Android 地址仅用于解释当前指纹的静态证据，未作为 hook 地址使用。

原有缓存索引会被 Unity 更新，必须由共存包独立持有。仅拦截 `__data` 的打开操作，尚不能保证 Unity 在自己的目录中找到该 cache key/version。已见 `__info` 样本和 native 的格式片段仍不足以完整证明索引格式与缓存键映射，因此本原型不自动生成、复制或共享可写索引。

音频层也可能在打开资源前检查自己的 hash dictionary。`ExistsLocalCache` 的 metadata 签名不能证明其原生实现、缓存键算法或实际路径；这些仍需在通过版本/会话保护的游戏进程里观察。当前 adapter 是可以复用的限定 I/O 层，Unity/Sound 的索引初始化、具体模块 hook 和真正资源加载属于下一阶段。

## 构建与验证

`build-adapter.ps1` 只构建新的 C adapter 与独立测试程序，不重建或替换已通过实机验证的 Go daemon / C probe。

```powershell
./build-adapter.ps1 -NdkRoot $ndkRoot -CMakeExecutable $cmakeExe `
  -OutputDirectory $adapterArtifactDirectory
```

输出中的 `adapter-build/seraph-resource-io-tests` 应在 Android 上使用独立可写 `TMPDIR` 运行。测试仅创建自己的随机 fixture、合成 UnityFS/Sound 文件，以及相应 clone 目录结构；不连接生产 broker，不读取原包资源或存档。任何 `/Android/data/` 下面的 TMPDIR 都会被拒绝。

17 项测试覆盖初始化与路径边界、直接 FD 的 pread/seek/mmap、真实 readonly write/shared mmap 拒绝、直接 fdopen/stdio 读取、local 新资源优先、写入/权限模式 passthrough、原错误和 broker 错误传播、非法/非普通/O_PATH/尺寸错误 FD 拒绝、失败清理，以及 192 次连续请求的 FD 归属。所有病例结束后核对合成源文件内容，并清理自己的明确 fixture 路径。

`adapter-build-manifest.json` 分开记录构建、16 KiB ELF 检查、与当前二进制 SHA 匹配的手机 fixture 结果，以及未执行的 clone UID / 实际游戏加载。跨应用 UID 的 socket、SELinux FD use、FUSE seek/mmap、游戏实际读取和 assetpack/PAD 复用仍需独立验收。
