<p align="center">
  <img src="resources/icon.png" width="128" height="128" alt="MyGo Comic icon" />
</p>

<h1 align="center">MyGo Comic</h1>

<p align="center">
  轻量、原生的 macOS 漫画与动图阅读器，基于 <a href="https://github.com/egoist/mygo">MyGo</a> 构建，支持本地文件夹、WebDAV（Alist 等）以及压缩包 / PDF / WebP &amp; GIF 动图。
</p>

---

## 核心特性

- **本地与远程双来源**
  - **本地漫画浏览**：直接浏览本机文件夹、支持访达右键文件夹 →「打开方式 → MyGo Comic」打开，支持 `⌘O` 在新标签页打开本地文件夹、`⇧⌘O` 打开本地漫画/图片。
  - **WebDAV 支持**：原生兼容 Alist / OpenList 及标准 WebDAV 服务器（Basic / Digest 认证），支持 HTTP Range 按需分片读取远程 `.zip`/`.cbz`，无需整包下载。
- **丰富的格式与动图支持**
  - 文件夹图片集、`.zip` / `.cbz`、`.rar` / `.cbr`、`.7z` / `.cb7`、`.pdf`。
  - 静态图：JPEG（含 JFIF）、PNG、WebP、AVIF、HEIC、BMP、TIFF 等（macOS ImageIO 硬件加速解码）。
  - **动图播放**：支持多帧 **GIF**（完整 disposal 帧合成）、**动态 WebP**、**APNG** 等按帧延时播放，条漫滚出视口自动休眠零开销。
- **专注流畅的阅读体验**
  - **三种阅读模式**：单页、双页跨页（自动识别宽跨页居中单显）、条漫竖向连读。
  - **日漫方向 (RTL)**：支持从右到左翻页、双页排布与进度条反向填充。
  - **四种画面适应**：适应窗口（滚轮翻页）、适应宽度（竖向滚动）、适应高度（横向滚动）、原始尺寸 1:1（双向滚动），并支持缩放、拖拽平移与 90° 旋转。
  - **右上角快捷工具栏**：一键切换阅读模式、日漫方向、画面适应、缩放重置与旋转（阅读模式与画面适应支持右键直选）。
  - **极简无感进度条**：底部 2px 细线与微弱页码，仅在悬停/拖动时展开交互滑块，不遮挡画面。
- **现代 macOS 桌面交互**
  - **固定可调分栏侧栏**：支持拖动调宽、双击重置、`B` 键收起/展开；内置多模式排序、实时筛选、可点击逐级路径面包屑、封面缩略图缓存、固定文件夹，以及上下键切换章节时自动高亮并滚动定位选中项。
  - **多标签页 & 多窗口**：支持多标签同时浏览不同目录/漫画，支持多开独立窗口，自动记忆阅读进度与偏好设置（纯 Go、零 CGO）。

## 快捷键

| 快捷键 | 功能 |
| :--- | :--- |
| `←` / `→` | 上一页 / 下一页（日漫 RTL 模式下自动反转） |
| `Space` / `PageDown` / `Backspace` / `PageUp` | 下一页 / 上一页 |
| `Home` / `End` | 跳转首页 / 末页 |
| `↑` / `↓` | 上一章 / 下一章 |
| `B` | 显示 / 隐藏左侧栏 |
| `⌘O` | 在新标签页打开本地文件夹 |
| `⇧⌘O` | 打开本地漫画或图片文件 |
| `⌘T` / `⌘W` | 新建 / 关闭当前标签页 |
| `⌘1` – `⌘9` / `⌃Tab` | 切换标签页 |
| `⌘N` | 新建窗口 |
| `⌘,` | 打开设置 |
| `⌘ + 滚轮` / 触控板捏合 | 缩放画面 |

## 开发与构建

需要 Go 1.24+（macOS 推荐使用 `CGO_ENABLED=0`，零 CGO 依赖）：

```bash
# 运行全部单元测试与 UI 布局测试
CGO_ENABLED=0 go test ./...

# 静态检查
CGO_ENABLED=0 go vet ./...

# 编译二进制
CGO_ENABLED=0 go build -o mygo-comic .
```

### 打包安装到 `/Applications`（macOS）

```bash
APP="dist/darwin-arm64/MyGo Comic.app"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp resources/Info.plist "$APP/Contents/Info.plist"
CGO_ENABLED=0 go build -o "$APP/Contents/MacOS/mygo-comic" .
codesign --force --deep --sign - "$APP"
rm -rf "/Applications/MyGo Comic.app"
ditto "$APP" "/Applications/MyGo Comic.app"
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "/Applications/MyGo Comic.app"
```

## 项目结构

```text
.
├── main.go                     # 应用入口、菜单、窗口管理与系统打开文件回调
├── mygo.json                   # MyGo 应用元数据
├── resources/
│   ├── icon.png                # 1024×1024 macOS 极简应用图标
│   └── Info.plist              # macOS Bundle 配置（含文件夹与漫画格式右键打开）
└── internal/
    ├── appview/                # MyGo 原生 UI（顶栏、侧栏、画布、设置、状态与 UI 测试）
    ├── archive/                # 文件夹 / ZIP / RAR / 7z / PDF 统一读取接口
    ├── decode/                 # 静态图、多帧动图（GIF/WebP/APNG）、缩略图与 PDF 渲染
    ├── localfs/                # 本地文件系统数据源
    ├── model/                  # 数据模型与自然排序
    ├── prefetch/               # 内存预算 LRU 与并发预取调度器
    ├── service/                # 统一业务服务、目录排序、封面提取与进度管理
    ├── store/                  # 原子写入 JSON 持久化存储
    └── webdav/                 # WebDAV 客户端与 HTTP Range ReaderAt
```

## License

MIT
