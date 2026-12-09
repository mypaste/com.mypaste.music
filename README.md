# 音乐播放器

MyPaste extension `com.mypaste.music` (version `1.9.7`).

这个页面也列在 ⌘K 启动器里：输入 `>` 找到「音乐」即可打开。

设置窗口的一级菜单「音乐」只有一个壳：左边 58px 的轨道列出目的地（首页、榜单、唱片架、队列、插件），右边是工作区，底下一条浮起的播放条横跨两栏。标题带写出当前页面的名字，搜索框与平台选择（网易云音乐、QQ 音乐、酷我，以及已安装的插件）在每一页的标题带里，所以在哪儿都能搜索；/ 把光标送进搜索框，Esc 往回退。首页是一块「每日推荐」主卡、一张电台卡和三条频道（热歌榜、新歌榜、我的收藏），最近 5 次搜索排成一行点得动的词。浏览是一面海报墙，收藏是一只唱片架，浏览的封面流是一组七张唱片。音乐页一打开就是「播放界面」，点任何一首歌也直接进来，不用再点按钮；用箭头回到曲库之后，中间那张能把它叫回来，点两侧的唱片就切到那首歌。「播放界面」铺满整页：封面模糊成整片底色，顶部胶囊标签在「正在播放」与「播放队列」之间切换，左边是歌名、一道短线、歌手与滚动的歌词，右边是倾斜的封面套，会跟着指针轻轻倾斜，封面与模糊的底色以不同深度错开（系统开启减弱动态效果时静止），底部一排是进度、随机、上一首、播放、下一首、循环，收藏与音量在右侧。在独立菜单窗口里，播放界面连标题带也一起占用，画布就是整个窗口，回到曲库时标题带复原。播放条右端与播放界面右侧都有一枚安静的「详情」按钮：打开一份信息页，列出平台、标识、音质、来源（平台接口 · 网易云、备用接口 · GD 音乐台、插件 · 洛雪音源）、歌词、播放地址、封面与时长，可一键复制，Esc 或点空白处关掉。Esc 或底部箭头回到曲库，播放条上的迷你封面再把它叫回来；还没有歌在播时，文案里只有一个「去曲库挑一首」，做的是同一件事。标题带里的平台选择只属于读者：播放一首歌不再改动它，从 QQ 的列表里点开一首网易云的收藏也不会把整页带走；存下的插件来源在载入后仍然成立，窗口关掉前刚选好的来源也会被记住。在设置窗口里按 Cmd+D 把页面拆成独立窗口时，正在播的歌会一起过去：同一首歌、同一支队列、停在同一个秒数——原件仍是声音的主人，新窗口不另起一份播放。

平台相关的一切都在扩展自己的进程里：搜索、榜单、播放地址与歌词只经宿主的 `network.outbound` 代理访问 manifest 声明的主机；请求除代理自身所带之外没有 cookie、referer 或 user agent。歌曲与封面由页面直接从平台给出的地址加载。平台搜索没有结果时再问一次 GD Studio 聚合接口（`music-api.gdstudio.xyz`）；QQ 音乐搜索改用 POST 问网关的移动方法，带一次新的 searchid；插件的搜索失败或空空如也时，同样只问一次聚合接口；平台解析不出可播放地址时，用同一首歌的名字与歌手在聚合接口找回那一行，页面改用实际播放的行；插件给出的地址拿得到却播不出来（错误页、网页内核不接受的格式）也一样——页面请运行时再兜底一次，并改用实际播放的行。聚合接口在负载下发 503，所以它的搜索、取流与歌词各重试一次。歌词沿一条来源链依次试：歌曲自己的平台（用它自己的 id）、聚合接口（先按 id，再按搜索）、其余内置平台（按搜索并比对同一首歌）；第一个非空的歌词算数，每个来源都记下命中、无歌词、未找到、失败与跳过。切歌是一笔交易：新地址真正播出来之前，上一首的歌、队列、位置、歌词与音频元素都原样保留。

播放源还可以是 YesPlayMusic 插件。「插件」页上方的地址框接受一个 GitHub 仓库、`owner/repo` 或主题页地址：填 `https://github.com/topics/yesplaymusic-plugin` 会列出该主题下全部仓库（按 star 排序，卡片显示名称、说明、star 与已安装版本，可「加载更多」），填单个仓库（可带 `/tree/分支/目录`）只检查那一个。检查先在 GitHub 上读取 `plugin.json` 与它引用的文件，列出名称、作者、star、文件数、版本与**它会访问的网络目的地**；缺少的设置当场显示成表单，值随安装一起保存，也可以装好之后在卡片上改。每个已安装插件一张卡片：启用开关、来源、目的地、设置、检查更新与卸载。搜索、播放地址与歌词都在扩展自己的 JavaScript 运行时里按插件的 `search` / `stream` / `lyrics` 导出执行，每次调用一个实例，有超时与请求次数上限；插件联网只能经宿主的 `network.managed` 代理——它可以在自己的 `permissions.network` 里声明每次请求的目的地，宿主只为这一次调用放行，仍然是唯一的中介。停用的插件不出现在平台菜单里；插件没有榜单，选中插件时首页与榜单给出提示。

Nothing about the platforms lives in the page: `music.request` searches, reads a chart, resolves a playable address and reads the lyric in the compiled `music` binary, which reaches the platforms only through the host's `network.outbound` proxy and the hosts its manifest declares (the three platforms, the GD Studio aggregator, and GitHub for the plugin marketplace); requests carry no cookie, referer or user agent beyond what the proxy itself sends. A search the platform answers with nothing — or with an error — is retried once through the GD Studio aggregator (`music-api.gdstudio.xyz`), whose rows stay NetEase songs with their own stream and lyric ids. A platform that cannot answer a playable address is rescued the same way, and the page adopts that row so the cover, lyric and queue follow what is playing. An address a plugin answered with can still be dead — an error page, a container the webview's media element refuses; the page then asks the runtime for the same rescue once and plays the row that actually sounds. The aggregator answers 503 under load, so its search, stream and lyric requests get one retry. QQ Music asks the gateway's mobile search method with a POST and a fresh searchid, and a plugin whose search fails or comes back empty is asked of the aggregator once too, the same rescue a platform row already gets. A lyric is looked for along a chain of sources — the song's own platform with its native id, then the aggregator by id and by search, then every other built-in platform by search-and-match — and the first non-empty one wins; each source is recorded as hit, none, miss, failed or skipped. A switch is one transaction: until the new address actually plays, the previous song, queue, index, lyric and audio element stay exactly as they were. Cmd+D detaches the menu into a window of its own, and the song that is playing goes with it: the same queue and the same second, stopped there, because the view it left keeps the audio. A quiet 详情 control at the end of the transport and on the player's right side opens one small sheet naming the platform, the id, the quality, the origin (platform API · 网易云, fallback · GD 音乐台, plugin · 洛雪音源), the stream address, the cover and the length, with a copy-all button, and a lyric row naming the source that answered it, or every attempt and its reason when none did; Esc or a click outside closes it. Audio and cover bytes never pass through the runtime, and no secret, entity, clipboard or history service is used.

A source can also be a YesPlayMusic plugin. The 插件 view takes a GitHub repository, `owner/repo` or a topic address in one box: `https://github.com/topics/yesplaymusic-plugin` lists every repository under that topic — most starred first, cards showing the name, description, stars and installed version, with 加载更多 — while a single repository (optionally `/tree/branch/dir`) inspects just that one. Inspection reads `plugin.json` and the files it names on GitHub before anything is installed, and shows the name, author, stars, file count, version and the network destinations the plugin will visit; settings it still needs appear as a form, their values save with the install, and can be changed later on the card. Each installed plugin has a card: an enable switch, its source, destinations, settings, 检查更新 and 卸载. Search, stream and lyric run inside the extension's own JavaScript runtime against the plugin's `search` / `stream` / `lyrics` exports, one instance per call, with a deadline and a request cap. A plugin may dial only what it declares in its own `permissions.network`, and the host grants those destinations for that one call through `network.managed` — the host stays the only proxy. A disabled plugin leaves the platform menu; plugins have no charts, so the home and chart views say so while one is selected.

The saved document — volume, source (a platform or `plugin:<id>`), favourites, recently played, the five searches, repeat and shuffle — lives behind `storage.plugin` and is normalised by the runtime on both read and write: a known source, a bounded volume, a known repeat mode and bounded lists, so a hand-edited file never reaches the page unchanged. The page never sees the stored file, the filesystem or the network outside the addresses the runtime resolves.

This repository is the extension's own source home. It contains only this extension's tracked source files. The published `.mypaste-plugin` archives and the marketplace index live in [`mypaste-extensions-catalog`](https://github.com/mypaste/mypaste-extensions-catalog).

The manifest speaks MyPaste plugin protocol v3. Installation, capability mediation, and content-digest verification are performed by the MyPaste desktop host.

## Files

- `mypaste.plugin.json`: package identity, the 「音乐」 menu entry, the placement-less `music.request` command, the four capabilities (`network.outbound`, `network.managed`, `storage.plugin`, `surface.network`) and the declared hosts (the three platforms, the GD Studio aggregator, and GitHub for the plugin marketplace).
- `panel.html`: the menu page — the rail, the poster wall, the record shelf, the coverflow, the 插件 view, the full-frame 播放界面, the transport, the host's theme tokens, and every platform request routed through the host.
- `src/`: the extension's own Go process — `internal/music` (NetEase, QQ, Kuwo, the GD Studio fallback and the lyric chain), `internal/ypm` (the YesPlayMusic plugin store, manifest and host resolution, the GitHub repository browser, and the QuickJS runner), `internal/host` (the line protocol and the storage/network calls), and `cmd/mypaste-music` (request dispatch, plugin management and state normalisation).

## Build

```bash
cd src && CGO_ENABLED=0 go build -trimpath ./cmd/mypaste-music
```

The released archive carries the `music` binary beside the manifest (darwin arm64 and amd64) plus the page. The binary embeds the QuickJS engine that runs the YesPlayMusic plugins, so each is about 37 MB: raise 设置 › 扩展 › 插件包上限 to 64 MB before installing the package, or the host refuses the archive at its default 16 MB entry ceiling.

## 致谢

播放源插件的格式与接口按 YesPlayMusic（GPL-3.0）的插件文档实现：https://github.com/qier222/YesPlayMusic/blob/main/docs/plugins.zh-CN.md 。本扩展不包含 YesPlayMusic 的代码，也不分发任何插件——插件由你从 GitHub 自行安装，许可与内容归各自的作者。插件沙箱使用 go-quickjs（MIT）：https://github.com/go-quickjs/go-quickjs ，国际化数据来自 go-intl（Unicode License V3）：https://github.com/go-quickjs/go-intl 。平台接口：网易云音乐（https://music.163.com）、QQ 音乐（https://y.qq.com）、酷我音乐（https://www.kuwo.cn）；聚合检索使用 GD Studio（https://music-api.gdstudio.xyz）；插件市场由 GitHub 提供（https://github.com）。

窗口、主题与剪贴板由 MyPaste 宿主提供：https://github.com/mypaste 。

## License

MIT. See [LICENSE](LICENSE).
