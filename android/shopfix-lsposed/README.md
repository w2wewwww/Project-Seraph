**Seraph ShopFix LSPosed 模块 0.1.29**

这是电脑 Steam 客户端已安装的 `Seraph.ShopFix 3.5.1` 的 Android 移植模块。包名为 `org.seraph.shopfix`，作用域固定为共存客户端 `com.heavenburnsred.seraph` 的主进程。原插件位于 `tools/shopfix/ShopFix.cs`；本模块重新解析 Android 实际 IL2CPP 声明，不使用 Windows RVA、机器码或支付 SDK 入口。

本版移植卡池、礼包、活动、交换所及服务器日历的排期逻辑。遭遇战额外覆盖挑战阶段、排名阶段、战斗页期间检查、开始按钮锁和对应 release 的结束时间；仅当同名 wave 手动排期当前有效时才开放开始入口。它需要同时安装并启用配套 **OfflineHelper 0.1.7**：两个模块通过进程内 C ABI 共用已观察到成功的 Unity 初始化、实际请求来源和关闭通知，各自只持有自己的功能钩子。关闭 OfflineHelper 的辅助开关仍可保留这个生命周期提供者。旧版 OfflineHelper 0.1.5 没有共享接口，不能作为 ShopFix 的提供者。

`0.1.1` 按当前 Android 实际声明修正积分活动 repository 的 `Get(string)`、带谓词的 `FindAll` 和 `get_topScoreAttackEvent`，真机已确认活动组 22 个接口全部安装。卡池 release 标签使用不可变索引；未匹配标签走原结果路径，只有可能修改的规则才读取并检查游戏来源。尚未测量性能提升。

| 功能 | 实现 | 保留的原生条件 |
| --- | --- | --- |
| 卡池 | 开启/到期/显示、起止时间、活动卡池列表补入、精确 release 标签 | 自动卡池保留强制隐藏和抽取次数限制；未在排期范围内的原有卡池沿用原结果 |
| 礼包 | 可用期限、可购买条件、起止时间、倒计时和期限文案 | 仅匹配真实 Pack 类型和服务返回的有效礼包；售罄仍拒绝 |
| 活动 | 支线、积分和 pickup 列表过滤与补入；异时层 `isOpened/isPlayable`；积分挑战入口；精确 release 条件；波状战阶段及总入口 | 未匹配的活动沿用原结果；原生谓词继续筛选列表；服务端战斗验证继续执行 |
| 交换所 | 普通及限定商店、独立 item/release 条件、限定标签别名、手动排期列表及商品补入；每个有效季度独立分类、完整季度标题及对应窗口的倒计时 | 原生 blocker、商品可见性和购买计数；保留原领域对象；未识别的原生季度保留原菜单 |
| 服务器日历 | `UnixTimeNow`、`ServerTime` 使用本机服务日历；新存档包创建使用服务真实时间 | 三个接口全部验证并安装才启用；原生固定时间范围和已排队/重试存档包的时间不重写 |

补入列表创建新的实际泛型 `List<T>`，里面使用原 repository 返回的领域对象，不复制购买状态。服务范围按功能组独立解码；排期 45 秒、时钟 15 秒后失效。网络、类型或数据验证失败时撤销对应覆盖，时钟无法证明时不继续使用依赖它的新排期。没有凭据或未观察到匹配的游戏本机请求时保持原结果。

`0.1.12` 将普通商店中 `uiType == 3` 的记录识别为季度商店，在 `InitializeUI`、`CreateShopEntity` 和 `CreateCategoryItemEntities` 调用原方法前重建季度分类，支持多于“目前季度／前一季度”的窗口。重建把每个开放季度放入独立分类，并按 Steam 端处理清空原生 `seasonList`，隐藏与单项分类不兼容的“目前季度／前一季度”双标签；重建后的分类列表由 GC handle 持续保活，引用字段按当前 IL2CPP ABI 写入对象指针并在写入后回读校验，避免 native 栈地址进入托管状态；线程内嵌套 UI 回调只允许外层重建一次，避免 Entity 与分类索引错位。分类对象继续引用原 `DomainShop`，不创建、重置或复制购买状态。季度对象取自原 repository 的字典值集合；Android 的 `FindAll` 仍会内联过滤已结束季度，不能用它读取旧季度。重建相关接口完成声明和安装检查后才启用；托管调用或来源检查失败时保留原菜单。运行时面板会分别记录这些 UI 入口的实际命中次数，并兼容当前 Android IL2CPP 对 `Dictionary.ValueCollection` 的不同类型限定写法。

`0.1.13` 补上 Steam 端已有的 Android 活动处理：为 `DomainEventPickUpRepository.FindAllVisibleList` 保留原谓词并补入有效 pickup；让 `DomainStoryHardModeEx.isPlayable` 与异时层排期一致；按有效积分排期开放 `CanChallenge`；为有效遭遇战补上静态 `isOpenWaveBattle` 入口；在取到匹配的活动 release 对象时更新 `closeAtUnixTimeSeconds`，覆盖游戏内联读取该字段的检查。每个新声明均通过 Android IL2CPP 实际类和签名解析，不使用 Steam RVA。

`0.1.14` 补上 Android 与 Steam 共有的订阅入口处理：在已验证的本机服务来源且至少有一组新鲜排期时，只对 `blocker.Subscription` 放行 `DomainBlockerRepository.IsBlocking`、`DomainBlocker.IsBlocking` 和 HC 商店订阅标签封锁，并让官方 Android 订阅 SKU 在客户端 master 期限检查失败时保持可见。`MonthlyMissionTopState.OnPressedPass` 没有移植 Steam 的 Windows 门控：Android ARM64 的实际实现先检查 `get_isPcMode()`，手机分支已经直接调用订阅回调。

`0.1.17` 在 `0.1.16` 的本地购买链基础上增加 Java 入口、动态类解析和重试诊断，确保动态加载 GameLib 后石英、礼包和订阅入口都在 `Shop.queryOrder` 处显示本地确认框。所有商品入口在确认后由 GameLib 对本地请求签名，普通 SKU 与订阅 SKU 分别进入本机 Lilypad 结算，再把匹配的订单交回 Unity。取消不会结算。提交确认由插件完成，不调用 Google Play；未完成与恢复查询返回无本地订单。Gateway 删除请求中的账号提示字段，只通过签名请求绑定的设备身份结算；普通商品按当前 master 目录映射并检查销售期，订阅按 SKU 映射至 `MasterSubscription` 并更新 `user_subscription_second`。Google Play 的购买提交路由保持关闭。

`0.1.18`–`0.1.20` 补齐购买前置响应：`Shop.queryPurchaseAlert` 返回完整的 `result=OK` 无警告结构，`Payment.verifyAge` 和 `Payment.registerAge` 返回成人年龄组，普通商品和订阅入口都可以到达 ShopFix 本地购买确认框。取消确认不会结算；最终确认后的实际入账路径仍由本机 Lilypad 的 `/payment/purchase` 或 `/payment/subscription/purchase` 处理。当前 0.1.20 已在设备 `791d8258` 覆盖安装并完成普通商品、轻型订阅的“打开原生确认 → 到达本地确认 → 取消返回商店”验证，未执行最终确认。

`0.1.22` 将本地购买确认框改为 Google Play 风格的白色卡片布局，包含客户端应用图标、本地商品、价格、本机服务端付款方式、Play 三角图标、订阅周期说明和绿色确认按钮。确认、关闭按钮使用 Android 原生 Ripple 点击反馈。窗口只显示 `Seraph Pay` 与“本机服务端”标识，不冒用 Google Play、Play Points 或虚构余额。后台服务继续负责商品目录、签名请求和结算，当前游戏 Activity 在主线程显示窗口并保留原有 GameLib 订单桥接。Android 后台进程不能直接创建游戏 Activity 窗口，因此“后台拉起”通过现有购买请求回调完成，取消、返回和窗口关闭都不会发起结算。

`0.1.23` 将一次性商品副标题改为已安装客户端的应用名称。付款方式行显示系统 Google Play 服务图标和一张遮蔽信息的 Seraph 本地虚拟卡面；卡面没有实际卡号。底部采用 Play 风格的点击条款句式，明确本地支付或 30 天订阅由 Seraph 服务处理，订阅不会自动续费，商品购买不会通过 Google Play 收费。Google Play 服务图标不可读取时回退到系统播放图标。

`0.1.24` 将付款图标改为 Google Play 商店应用图标，将付款方式副标题改为“默认付款方式”，并把卡面文字改成虚拟卡的遮蔽样式。底部说明采用常见付款条款句式，保留 30 天订阅期限及不自动续费说明；Play 商店图标不可读取时回退到系统播放图标。

`0.1.25` 使用提供的 Google Pay 顶栏图像替换文字标题，付款行使用提供的 Mastercard 图标与卡片信息图，移除 Play 图标卡片。一次性商品副标题优先读取原始官服包 `com.heavenburnsred` 的应用名称。

`0.1.26` 保留用户提供的 Mastercard 左侧图标，右侧改用文本显示卡片品牌和尾号；卡片信息图不再用于付款行。Google Pay 顶栏图缩小到接近原文字标题的尺寸。

`0.1.27` 针对 Android 客户端 `6.14.0` 的季度交换所菜单路径，增加 `ExchangeShopTopState.OnStateBegin`、`OnLoadComplete` 和 `UpdateShop(bool)` 生命周期入口。生命周期原方法完成后重新生成季度分类，并通过 `UpdateShop(true)` 刷新当前页面；重复进入会重新整理同一套分类。分类字段写入中途失败时恢复原分类、标签和选择索引，保留原菜单。

`0.1.28` 修复首次进入交换所时右侧商品区域为空的问题。生命周期重建后会读取当前 `UIExchangeShop`，重新创建 `UIExchangeShop.Entity`，调用 UI 的 `Set`、`RefreshShopItemListTransform` 和 `UpdateFocusObject`，确保首次进入已经绑定商品列表。缺少 UI 实例时保留原刷新路径，等后续生命周期入口再次处理。

`0.1.29` 使用 `uiInstance` 字段的实际声明解析 `UIExchangeShop` 类型，适配 Android 构建中 UI 类型的程序集归属差异，避免菜单组因硬编码程序集名而被整体关闭。

`0.1.21` 修复手机端订阅完成后月费任务奖励仍锁定，并补齐 Steam 端的订阅状态枚举回查：客户端主数据用 Android SKU 查找订阅存档，而本机 Lilypad 将共享存档写为数字 `MasterSubscription` ID。`UserDataTable.getOrNullUserSubscriptionSecond` 在本机服务来源已验证且订阅覆盖可用时，对两种官方 SKU 增加数字 ID 回退读取；`DomainSubscriptionStatusRepository.GetOrNull(SubscriptionType)` 在原结果为空时把 `Low` / `Middle` 回查到 `115094001` / `115094002`。两条路径都保持主数据、Google 商品 SKU 和存档内容不变，未知键、原结果已有对象或服务不可用时继续原样返回。运行时状态日志分别记录订阅状态 hook 的命中和回退次数。

商品目录、购买订单和订阅状态由手机端 SDK Gateway 适配 Android SKU。服务端依旧要求 loopback 请求以及已持久绑定的 requestor，不回退到最近登录账号，也不信任请求体里的 `userId` 或 `xuid`。本地服务端落账后，客户端 `submit` 只完成 GameLib 回调，不重复请求外部商店。

在游戏左上角快速连点三次打开深色面板。入口只观察触摸事件，不拦截游戏操作，也不显示悬浮按钮。标题可拖动，位置独立保存。所有开关、本机地址、掩码管理凭据和“保存并同步”都在游戏内，未增加设置 Activity、桌面入口或调试弹窗。面板使用当前窗口、系统栏和键盘的可见边界，上下滚动查看。原来的 S 面板、模拟战数值和队伍设置保留。

设置保存在共存客户端私有的 `seraph_shopfix.xml`，位置在 `seraph_shopfix_ui.xml`。凭据只供手机本机管理接口使用，不进入 native 设置协议、日志、源码或构建包。安装时可以从手机当前 Seraph 服务的私有 token 初始化；不从电脑服务复制账号或存档。新安装默认开启排期功能和五组开关，实际覆盖仍需本机来源、有效范围与接口条件同时成立。

安装顺序：

1. 正常结束游戏操作并完全退出共存客户端。
2. 安装配套 `Seraph.OfflineHelper-LSPosed-0.1.7.apk` 和 `Seraph.ShopFix-LSPosed-0.1.29.apk`；已有兼容的共享生命周期提供者可保留。
3. 在 LSPosed 中同时启用两个模块，每个模块的作用域只选择 Seraph 共存客户端的机主用户。
4. 重新启动共存客户端，在左上角快速连点三次查看本机排期；需要刷新时点“保存并同步”。
5. 实际进入相应卡池、礼包、活动和交换所页面，分别核对接口调用、修改记录和页面表现。

构建、测试和安装示例（PowerShell）：

```powershell
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' -X utf8 android\shopfix-lsposed\build.py --version-code 43 --output E:\seraph-build-cache\android-lsposed-shopfix\builds\fresh-output
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' -X utf8 android\shopfix-lsposed\tests\run.py --output E:\seraph-build-cache\android-lsposed-shopfix\tests\fresh-parser --api E:\seraph-build-cache\android-lsposed-shopfix\device-verification\20261216\scope-api-readonly
& 'C:\Users\Silent\.cache\codex-runtimes\codex-primary-runtime\dependencies\python\python.exe' -X utf8 android\shopfix-lsposed\tests\run_runtime_device.py --serial 791d8258 --output E:\seraph-build-cache\android-lsposed-shopfix\tests\fresh-runtime
& .\android\shopfix-lsposed\install.ps1 -Apk 'E:\seraph-build-cache\android-lsposed-shopfix\builds\fresh-output\Seraph.ShopFix-LSPosed-0.1.29.apk' -Serial 791d8258 -RootInstall
```

构建工具验证 ARM64、16 KiB ELF/APK 对齐、签名、实际模块 DEX 和作用域；Xposed API 只用于编译，不打包原游戏文件。脚本使用手机已有 root 和标准包安装器，不自动结束游戏或修改 LSPosed 数据库。

已完成的独立检查为 53 项 Java 解析、50 项 native 范围检查和 155 项 ARM64 生产运行时检查。真实手机只读响应解析出 73 个有效卡池、5 个礼包、1 条手动活动和 428 个兑换规则身份；卡池包含 `always` 永久开启状态。ARM64 检查覆盖实际泛型集合声明、原对象及购买计数、原谓词/隐藏/限次、失败回退、并发回调和重入关闭。它们在独立进程中运行，不作为游戏效果验收。

真实共存客户端已加载 `0.1.1` 和配套 `0.1.6`，总计 56 个 ShopFix 接口安装成功，来源证明为手机自身 `http://127.0.0.1:18443`；五组排期均已同步，运行时失败计数为 0。卡池、石英礼包、季度交换所、记忆庭园、故事活动列表和第 107 期积分挑战预览均已打开。S 与“商”浮窗共存，原力气／耐久 `20000 / 30000`、18 行队伍设置和 S 保存位置保留。

一个旧免费卡池的列表横幅仍显示“剩余 0 分”，已记录为页面差异；未执行购买、兑换、抽取或进入战斗。注入、接口修改、页面观察和交易接受的具体边界见 [验证记录](DEVICE-VERIFICATION.md)。
