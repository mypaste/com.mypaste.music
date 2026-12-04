# 音乐播放器

MyPaste extension `com.mypaste.music` (version `1.7.4`).

这个页面也列在 ⌘K 启动器里：输入 `>` 找到「音乐」即可打开。

设置窗口的一级菜单「音乐」只有一个壳：左边 58px 的轨道列出目的地（首页、榜单、唱片架、队列、音源），右边是工作区，底下一条浮起的播放条横跨两栏。标题带写出当前页面的名字，搜索框与平台选择（网易云音乐、QQ 音乐、酷我）在每一页的标题带里，所以在哪儿都能搜索；/ 把光标送进搜索框，Esc 往回退。首页是一块「每日推荐」主卡、一张电台卡和三条频道（热歌榜、新歌榜、我的收藏），最近 5 次搜索排成一行点得动的词。浏览是一面海报墙，收藏是一只唱片架，浏览的封面流是一组七张唱片。音乐页一打开就是「播放界面」，点任何一首歌也直接进来，不用再点按钮；用箭头回到曲库之后，中间那张能把它叫回来，点两侧的唱片就切到那首歌。「播放界面」铺满整页：封面模糊成整片底色，顶部胶囊标签在「正在播放」与「播放队列」之间切换，左边是歌名、一道短线、歌手与滚动的歌词，右边是倾斜的封面套，会跟着指针轻轻倾斜，封面与模糊的底色以不同深度错开（系统开启减弱动态效果时静止），底部一排是进度、随机、上一首、播放、下一首、循环，收藏与音量在右侧。在独立菜单窗口里，播放界面连标题带也一起占用，画布就是整个窗口，回到曲库时标题带复原。播放条右端与播放界面右侧都有一枚安静的「详情」按钮：打开一份信息页，列出平台、标识、音质、来源（平台接口、备用接口或音源脚本）、播放地址、封面与时长，可一键复制，Esc 或点空白处关掉。Esc 或底部箭头回到曲库，播放条上的迷你封面再把它叫回来；还没有歌在播时，文案里只有一个「去曲库挑一首」，做的是同一件事。在设置窗口里按 Cmd+D 把页面拆成独立窗口时，正在播的歌会一起过去：同一首歌、同一支队列、停在同一个秒数——原件仍是声音的主人，新窗口不另起一份播放。

平台相关的一切都在扩展自己的进程里：搜索、榜单、播放地址与歌词只经宿主的 `network.outbound` 代理访问 manifest 声明的八个主机，以及读者在「音源接口」里填的最多四个来源；请求除代理自身所带之外没有 cookie、referer 或 user agent。歌曲与封面由页面直接从平台给出的地址加载。平台搜索没有结果时再问一次 GD Studio 聚合接口（`music-api.gdstudio.xyz`）；平台解析不出可播放地址时，用同一首歌的名字与歌手在聚合接口找回那一行，页面改用实际播放的行。切歌是一笔交易：新地址真正播出来之前，上一首的歌、队列、位置、歌词与音频元素都原样保留。

读者也可以导入洛雪音乐音源脚本。「音源」页导入 `.js`（粘贴或从文件选择，最多 96 KiB），每份脚本一张卡片：名字、版本、来源、警告、一个启用开关和「编辑」。开关可同时打开多个，取址时按列表顺序依次尝试；「编辑」把脚本的源代码放回输入框，保存后替换原脚本。「重新检查」在沙箱里载入每份脚本、不联网，写出「可用 / 异常 / 失效」与检查时间——「异常」通常是还差一个网络目的地，「失效」是脚本根本载入不了；「优先用音源脚本」让脚本先于平台自己的接口取址，所有脚本都答不上时平台接口照常播放。脚本在 runtime 的 QuickJS 沙箱里按 LX API 运行（`lx.request`、`lx.send`、`utils.buffer/crypto/zlib`），每次取址一个实例，有取址次数上限与超时；它只能访问读者授权过的来源，被拒绝时错误会点名那个来源，在 设置 › 扩展 › 音乐播放器 › 音源接口 里填入即可。脚本只留在扩展私有目录，从不进入页面状态。

Nothing about the platforms lives in the page: `music.request` searches, reads a chart, resolves a playable address and reads the lyric in the compiled `music` binary, which reaches the platforms only through the host's `network.outbound` proxy, the eight hosts its manifest declares and up to four origins the reader types under 音源接口; requests carry no cookie, referer or user agent beyond what the proxy itself sends. A search the platform answers with nothing — or with an error — is retried once through the GD Studio aggregator (`music-api.gdstudio.xyz`), whose rows stay NetEase songs with their own stream and lyric ids. A platform that cannot answer a playable address is rescued the same way, and the page adopts that row so the cover, lyric and queue follow what is playing. A switch is one transaction: until the new address actually plays, the previous song, queue, index, lyric and audio element stay exactly as they were. Cmd+D detaches the menu into a window of its own, and the song that is playing goes with it: the same queue and the same second, stopped there, because the view it left keeps the audio. A quiet 详情 control at the end of the transport and on the player's right side opens one small sheet naming the platform, the id, the quality, the origin (platform API, fallback or source script), the stream address, the cover and the length, with a copy-all button; Esc or a click outside closes it. Audio and cover bytes never pass through the runtime, and no secret, entity, clipboard or history service is used.

The player can also borrow the reader's own LX Music source scripts. The 音源 view imports a `.js` script (pasted or picked from a file, at most 96 KiB) and gives each script a card: its name, version, origins and warnings, an enable switch and 编辑. Switches are independent — several scripts can be on at once and they are tried in list order; 编辑 puts the source code back in the box and saving replaces that script. 重新检查 loads every script in the sandbox without dialling anything and writes 可用 / 异常 / 失效 with the time of the check — 异常 usually means one origin is still unauthorised, 失效 means the script cannot load; 优先用音源脚本 asks every enabled script for the address before the platform's own API, and when none can answer the platform path still plays the song. Each script runs inside the runtime's QuickJS sandbox with the LX API it expects (`lx.request`, `lx.send`, `utils.buffer/crypto/zlib`), one instance per resolve, with a fetch cap and a deadline. A script may only dial an origin the reader authorised — the manifest's eight hosts plus up to four origins typed in 设置 › 扩展 › 音乐播放器 › 音源接口 — and a refusal names the origin the script wanted. The scripts stay in the package's private storage, never in the page state.

The saved document — volume, source, favourites, recently played, the five searches, repeat, shuffle and the LX-first preference — lives behind `storage.plugin` and is normalised by the runtime on both read and write: a known source, a bounded volume, a known repeat mode and bounded lists, so a hand-edited file never reaches the page unchanged. The page never sees the stored file, the filesystem or the network outside the addresses the runtime resolves.

This repository is the extension's own source home. It contains only this extension's tracked source files. The published `.mypaste-plugin` archives and the marketplace index live in [`mypaste-extensions-catalog`](https://github.com/mypaste/mypaste-extensions-catalog).

The manifest speaks MyPaste plugin protocol v3. Installation, capability mediation, and content-digest verification are performed by the MyPaste desktop host.

## Files

- `mypaste.plugin.json`: package identity, the 「音乐」 menu entry, the placement-less `music.request` command, the three capabilities (`network.outbound`, `storage.plugin`, `surface.network`), the eight declared hosts and the four `configuredHosts` settings the reader fills with an origin.
- `panel.html`: the menu page — the rail, the poster wall, the record shelf, the coverflow, the 音源 view, the full-frame 播放界面, the transport, the host's theme tokens, and every platform request routed through the host.
- `src/`: the extension's own Go process — `internal/music` (NetEase, QQ, Kuwo and the GD Studio fallback), `internal/lx` (the LX source-script store and its QuickJS sandbox), `internal/host` (the line protocol and the storage/network calls), and `cmd/mypaste-music` (request dispatch and state normalisation).

## Build

```bash
cd src && CGO_ENABLED=0 go build -trimpath ./cmd/mypaste-music
```

The released archive carries the `music` binary beside the manifest (darwin arm64 and amd64) plus the page. The binary embeds the QuickJS engine that runs the LX source scripts, so each is about 37 MB: raise 设置 › 扩展 › 插件包上限 to 64 MB before installing the package, or the host refuses the archive at its default 16 MB entry ceiling.

## 致谢

音源脚本按洛雪音乐（LX Music）的脚本 API 运行（Apache-2.0）：https://github.com/lyswhut/lx-music-desktop ；脚本由你导入，不随扩展分发。脚本沙箱使用 go-quickjs（MIT）：https://github.com/go-quickjs/go-quickjs ，国际化数据来自 go-intl（Unicode License V3）：https://github.com/go-quickjs/go-intl 。平台接口：网易云音乐（https://music.163.com）、QQ 音乐（https://y.qq.com）、酷我音乐（https://www.kuwo.cn）；聚合检索使用 GD Studio（https://music-api.gdstudio.xyz）。

窗口、主题与剪贴板由 MyPaste 宿主提供：https://github.com/mypaste 。

## License

MIT. See [LICENSE](LICENSE).
