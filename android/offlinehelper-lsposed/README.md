**Seraph 离线辅助 LSPosed 模块 0.1.7**

这是 Steam 端 `Seraph.OfflineHelper` 0.1.6 的独立 Android 移植。模块包名为 `org.seraph.offlinehelper`，作用域固定为共存客户端 `com.heavenburnsred.seraph` 的主进程。它提供游戏内浮窗、可拖动的半透明悬浮球和 ARM64 IL2CPP 钩子，新安装默认关闭全部辅助。

`0.1.5` 按 Steam 面板组织控制项：深色半透明窗口、灰色按钮、六人八项属性表、SP 三种模式、迷宫开关和模拟战指定数值。点击圆形 `S` 悬浮球打开或关闭；拖动悬浮球或面板标题可移动。面板按当前可用窗口整体缩放；很小的窗口保留最小字号，并允许上下滚动，较宽的表格和控制行可以左右滚动。位置按游戏 Activity 的可用窗口保存和限制，键盘出现、窗口缩放或 Activity 重建后继续适配。面板之外的区域仍可操作游戏。

所有编辑、应用和保存都在游戏内完成。独立设置 Activity、桌面启动入口、调试对话框及剪贴板转移流程已移除。正常面板只显示简短状态，详细运行快照仍记录到 LSPosed 日志。

首次 `0.1.1` 注入验收在 Android 16 真机、LSPosed `2.2.2 (7954)`、共存客户端 `6.13.5 / 4712` 上观察到原始 Unity 初始化成功返回。三个生命周期包装器和 41 个功能钩子全部安装，五组接口均可用，游戏正常进入标题页。**这一历史记录确认了真实原生注入；标题页的游戏调用计数和数值修改计数仍为 0，不作为战斗效果证据。** 详见 [真机验证记录](DEVICE-VERIFICATION.md)。先前的 `6.13.10` 静态声明审计是独立证据，不代表手机运行版本。

`0.1.4` 修复模拟战指定力气/耐久只修改计算结果、没有同步到战斗角色的问题。模拟战角色的 `get_deckIndex` 在真实战斗中会抛出托管异常；现在按已验证的来源风格读取编组，来源暂时不存在时保留模拟战身份并继续同步六项战斗属性。模拟战状态晚于角色初始化就绪时也会继续尝试同步。队伍属性仍只匹配可确认的编组和风格，且同一角色的队伍属性优先于模拟战指定数值。

游戏内面板按自然游戏回调中读取的战斗字段显示已同步人数，`battle` 和 `recentArcadeBattles` 日志快照保留当前及近期模拟战的实际值。UI 线程只读取已发布的快照；独立 ARM64 回归程序与真实游戏验收分别记录。

`0.1.4` 已在共存客户端 `6.13.6 / 4726` 的真实模拟战中验收指定值：六人的六项战斗基础属性先同步为 1500；同一场战斗保存力气 2000、耐久 3000 后，六人的力量/灵巧/智力更新为 2000，体力/精神/幸运更新为 3000，属性组保持可用。保存后返回战斗并触发正常角色或技能读取，再查看面板即可核对更新。完整证据见 [真机验证记录](DEVICE-VERIFICATION.md)。

| Steam 功能 | Android 实现 | 运行条件 |
| --- | --- | --- |
| 六人 DP、HP 和六项属性 | 游戏内表格编辑普通及特殊编组；按实际队伍编号和 64 位风格 ID 绑定；可读取单队或全部队伍原值 | 当前队伍成员唯一，或当前战斗管理器实际玩家列表中位置 1–6 的真实角色 |
| SP | 技能不消耗 SP；开场 SP 99；保留原技能调用和状态集合 | 当前战斗玩家、对应接口通过、本地服务匹配 |
| 普通迷宫 | 体力保持 100 | 当前普通迷宫 Playing、体力上限至少 100，当前数据对象和迷宫 ID 同时匹配 |
| 技术模拟战 | 核对原公式后解除属性上限，或设置力气/耐久；重新计算三项均值 | 当前 Playing/Paused 模拟战、当前 partyStatus、计算结果与原公式一致 |
| 停用与清理 | 下一次自然游戏回调恢复基础值；保留 HP/DP 伤害比例，不复活；战斗结束和 VM 关闭释放 GC handles | 原始游戏回调仍可正常执行 |

`0.1.6` 增加供独立 [ShopFix 模块](../shopfix-lsposed/README.md) 使用的进程内生命周期接口。它转发已经观察到成功的 Unity 初始化、当前实际请求来源及关闭前通知，并使用现有 ShadowHook 注册表区分两者的钩子所有权。ShopFix 自行核对实际声明；两者不重复包装 init、shutdown 或网络请求入口。原有模拟战修复、游戏内 S 面板、设置协议和队伍行保留。使用 ShopFix 时两个 LSPosed 模块都须启用；OfflineHelper 的辅助开关可以独立关闭。

模块不包含原游戏程序、资源或存档。

`0.1.7` 补齐 Steam 端的完整战型名称和特殊编组读取。属性表直接显示游戏的 `DomainCard.extendedName`，长名称在原列内换行；原值和数值配置继续按队伍编号、64 位风格 ID 保存，名称不会参与绑定。编组列表来自当前游戏实际创建的队伍及编组界面的 `displayableDecks`，显示异时层中央、卫星、交替队伍等名称，保留游戏的负编号；“读取全部队伍”遍历这份实际列表。最多独立保存 64 支队伍的属性。

战斗中以当前管理器的真实 `playerList` 确认角色，切换队伍后更新绑定并恢复离场角色。待机角色和重复位置不会被按记录顺序选中；同一战型在两支队伍中可以保存不同数值。模拟战来源编组未知时仍可应用指定力气/耐久，未知身份不会与合法负编号队伍混淆。独立 ARM64 程序的合成回归检查和真实游戏验收分别记录在 [验证记录](DEVICE-VERIFICATION.md)。

安装及启用顺序：

1. 安装构建输出中的 `Seraph.OfflineHelper-LSPosed-0.1.7.apk`。
2. 在 LSPosed 中启用模块，作用域只勾选 Seraph 共存客户端。需要支持经典 Xposed API 93 和 Native Hook API 的 LSPosed。
3. 正常结束当前游戏会话，再完整结束并重启共存客户端进程。仅回到标题或重新打开 Activity 不会重新注入已经加载的 IL2CPP。
4. 点击游戏内透明 `S` 悬浮球，直接在面板编辑、应用。新安装默认本地地址为 `http://127.0.0.1:18443`；已有配置保留原地址和各项数值。

设置保存到共存客户端自己的私有 `seraph_offlinehelper` SharedPreferences。首次启动从旧模块的 LSPosed 共享设置迁移全部开关、地址、力气/耐久和所有队伍行；没有读到旧文件时保持默认关闭，并继续尝试迁移，直到旧配置可读或用户主动保存。完成迁移或游戏内保存后，旧设置轮询不会覆盖游戏内配置。悬浮位置和所选编组保存在单独的 `seraph_offlinehelper_ui` 文件。模块更新保持同一包名、签名和严格设置协议。

属性设置先用“上一队 / 下一队”选择辅助编辑的编组，点击“读取所选队伍原值”，再返回游戏打开该编组以触发自然读取。新的读取结果直接预填到面板，编辑、勾选角色后点“应用属性”。“读取全部队伍原值”在自然游戏回调中逐队读取，空队伍会跳过；每次请求使用独立序号，旧缓存不能冒充本次成功结果。部分人数的编组也可读取。

读取只生成未保存的预填数据，不自动启用属性。各队伍未应用的输入在切换编辑目标时保留；“应用属性”只替换所选队伍，其他队伍保持原值。所有成员的数字先整体校验，错误时本次不写入任何属性。SP 和各开关独立保存，“停用全部功能并恢复”不受尚未完成的数字输入影响。“应用战局数值”同时开启模拟战突破上限和指定值，保留所有队伍配置。编组内重复风格或无法唯一识别的成员不自动选择；更换位置仍按队伍和风格识别。

客户端更新时，模块通过实际 IL2CPP 程序集、类型、参数、返回值、byref 和字段存储声明定位方法，并检查入口属于当前 ARM64 可执行映射。没有 Windows RVA、客户端版本白名单或固定构建指纹启用门槛。每个功能组独立安装，失败会回滚并显示具体原因。战斗识别失败时，依赖它的属性和 SP 停用；迷宫和模拟战单独检查。接口声明保持兼容的更新通常不需要重新打包客户端；Unity ABI、接口语义或 LSPosed Native API 变化仍可能需要更新模块。

LSPosed 提供作用域注入和原生库加载观察，实际 ARM64 跳转复用共存客户端已有的 ShadowHook 后端。模块不打包第二份引擎，也不改变客户端的默认模式。生命周期入口仅跟随已验证映射内的纯 `B` 或 `LDR + BR` 跳转，再在当前 IL2CPP 实现或 Seraph 引导代理上安装包装器，保留原调用链。后端公共导出通过加载回调句柄解析；当 Java 原生加载没有提供对应回调时，可从唯一已加载的 ARM64 ELF 的受限动态表解析。部分客户端未导出 `shadowhook_get_init_errno`，此时必须先确认 init、init_utf16 和 shutdown 三个既有客户端代理均存在。客户端缺少兼容后端、代理或实际方法声明时，模块显示具体错误并保持对应功能停用。

任何辅助修改都再次读取 `HTTPComm.UWRServerRequest.BaseUri`，要求它与设置中的 HTTP/HTTPS 本机 origin 一致。模块不重定向网络。UI 线程只发布配置和读取诊断；Unity 对象访问、数值修改和恢复均在自然游戏回调中执行。诊断分别记录“已安装钩子”“游戏实际调用”“数值修改”，内部原值读取不计入游戏调用。

构建、测试和安装示例（PowerShell，按实际路径调整）：

```powershell
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' android\offlinehelper-lsposed\build.py
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' android\offlinehelper-lsposed\tests\run.py
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' android\offlinehelper-lsposed\tests\run_runtime_device.py --serial 791d8258 --output 'E:\seraph-build-cache\android-lsposed-offlinehelper\tests\runtime-regression'
& .\android\offlinehelper-lsposed\install.ps1 -Apk 'E:\seraph-build-cache\android-lsposed-offlinehelper\builds\0.1.7-style-multiteam-20261217-final\Seraph.OfflineHelper-LSPosed-0.1.7.apk' -Serial 791d8258 -RootInstall
```

构建需要缓存中的 Android NDK 30、SDK 36、CMake 4.1.2、JDK、固定 SHA-256 的 compile-only Xposed API 82 JAR 和现有签名密钥。APK、测试产物、静态分析和未裁剪调试库均在 E: 缓存中。DEX 只包含模块自身类；ARM64 ELF 和 APK 原生库保持 16 KiB 对齐。签名口令从外部文件读取。

`-RootInstall` 使用手机已有的 root 权限，将模块传到固定临时路径、核对 SHA-256 后调用标准包安装器；不会设置 LSPosed 作用域。已有作用域通过管理器保留，修改作用域仍使用 LSPosed 管理器。游戏私有配置及旧配置迁移使用单行 Base64 envelope，避免 Android 设置 XML 的缩进污染；解包后 Java/C++ 仍使用同一严格的原始协议。

真机验收先使用默认关闭的配置核对注入、接口和真实游戏调用；有数值修改的测试应使用隔离账号/数据库。当前两端存档的首次同步冲突继续保留两份，由用户选择同步方向；本模块不执行存档同步或修改同步决策。源码移植过程中没有改写既有 Steam 插件、Android 客户端、管理器、服务端或存档。
