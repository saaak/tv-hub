# TVHub · 监控电视 / Android 盒子上的开源应用更新

一个常驻的 Go 服务：通过 ADB（网络调试）读取电视盒子上已安装的应用与设备信息，按你配置的
GitHub 仓库定时检查 Release，再根据设备 ABI 选择对应的 APK，通过 ADB 安装回电视。

```
浏览器 ─→ Web UI/API (8026)
                │
                ├─ ADB (adb pair / connect / shell / install) ─→ Android TV / 盒子
                │
                └─ GitHub releases.atom + expanded_assets ─→ 选择 APK ─→ 下载 ─→ adb install
```

主要能力：

- **设备管理**：局域网 ADB 连接（Android 11+ 无线调试配对码 / 老设备 `IP:5555`），读取型号、
  Android 版本、SDK、ABI 列表、已安装应用（包名、版本号、是否系统应用）。**ADB 按需连接**：
  读完设备信息/应用列表后立即 `adb disconnect`，只有读取和安装时才临时占用，不会一直占着盒子，
  其他 ADB 工具随时可以连。
- **局域网扫描**：「设备」页点「扫描局域网」可自动识别当前 IPv4 网段（或手填 CIDR），探测
  `5555` 端口并用 adb mDNS 查找 Android 11+ 无线调试入口；只做连通性探测，不会自动连接，
  结果可一键添加为设备。
- **首次流程**：添加设备 → 自动读取应用列表 → 在「应用」页勾选要监控的应用并填写 GitHub 仓库
  （`owner/repo`）→ 定时检查 → 在「更新」页安装（或勾选自动安装）。应用列表可以按
  「第三方应用 / 系统应用 / 已监控 / 全部」筛选，默认只显示第三方应用。
- **应用图标**：刷新设备/打开应用列表后会在后台预取第三方应用的图标（逐个 APK，临时连接、
  取完立即释放 ADB），支持 PNG、自适应图标和 Android vector 图标（矢量转成 PNG）。图标按
  `应用 + 版本` 缓存到 `<data>/icons/`，列表只请求已缓存的图标，不再因缺图标阻塞或反复拉 APK；
  提取失败会写 `.fail` 负缓存，同一版本不会重复拉取，升级版本后才会重试。设备离线或暂未取到图标时
  显示首字母占位图标。系统应用不会自动预取图标，避免拉取体积很大的系统 APK。
- **Release 监控**：不依赖 GitHub API token，使用 `https://github.com/<repo>/releases.atom`、
  `releases/latest` 的重定向和 `releases/expanded_assets/<tag>`，不受 API 60 次/小时限制；
  优先取 GitHub「Latest release」（稳定版），仓库只有预发布时回退到 Atom 最新一条。出站代理可选。
- **版本选择**：默认用文件名里的 ABI 关键字（`arm64-v8a` / `aarch64` / `armv8`、
  `armeabi-v7a` / `armv7`、`x86_64`、`x86`、`universal` / `noarch` 等）匹配设备 `abilist`；
  也可在设置里配置 OpenAI 兼容模型，并给单个应用勾选「AI 选择安装包」，AI 失败自动回退规则。
  还可以给单个应用填资产关键词做预过滤。
- **安装**：`adb install -r`，安装成功后回读设备上的版本号并更新状态。
- **手动安装（「安装」页）**：
  - 上传本地 `.apk`（最大 1GB），临时保存后通过 ADB 安装到所选设备，完成后删除上传文件；
  - 直接填 GitHub 仓库 / Release 链接：`owner/repo`、`https://github.com/owner/repo`（最新稳定版）、
    `.../releases/tag/<tag>`（指定版本）或 `.../releases/download/<tag>/<file>.apk`（指定 APK）。
    服务会结合设备 ABI（可勾选 AI 选择安装包，支持资产关键词过滤）选择 APK、下载并安装。
    **安装后默认加入自动更新**：解析 APK 包名，把这个应用的监控配置写为当前仓库、资产关键词、
    AI 选项和 `auto_install=true`，并把刚安装的 tag 记为已安装版本；之后定时检查发现新版本就会
    自动安装（安装页可取消勾选）。上传安装没有仓库来源，仍需到「应用」页手动配置。
  安装完成后自动刷新设备应用列表，ADB 连接随操作结束立即释放。
- **设置**：出站代理、AI 接口（OpenAI 兼容 `/chat/completions`）、定时检查间隔（秒）。

## 快速开始

```sh
cp config.example.yaml config.yaml      # 按需修改
make verify                            # 容器内 go vet + go test
make build                             # 容器内 go build → dist/apphub
./dist/apphub -config config.yaml
```

打开 `http://<NAS>:8026`。

### 配置文件

见 `config.example.yaml`。几个关键项：

| 配置 | 说明 |
|---|---|
| `server.listen` | Web/API 监听地址，默认 `:8026` |
| `server.gateway_prefix` | 通过飞牛统一网关访问时的路径前缀（如 `/app/tv-hub`），端口直连留空 |
| `storage.path` / `downloads_dir` | SQLite 与 APK 暂存目录（默认 `/app/data/...`） |
| `adb.binary` / `timeout_sec` / `install_timeout_sec` | 容器内用 `adb`；安装大 APK 可调大超时 |
| `poll.interval_sec` | 定时检查间隔，最小 30 秒，默认 300 |
| `proxy.url` | GitHub / 下载 / AI 的出站代理（http、https、socks5），网页设置会覆盖 |
| `ai.*` | OpenAI 兼容接口，`base_url` 一般以 `/v1` 结尾；模型、key、超时 |

网页「设置」里的值存在 SQLite，优先于 `config.yaml`。

### 飞牛 fnOS 应用包（fPK）

也可以把 app-hub 打成 fnOS 原生应用（应用名 `tv-hub`，显示名 `TVHub`），包里直接带 Go
二进制、adb 及所需共享库，不依赖 Docker，也不需要宿主机装 adb：

```sh
make fpk                     # 生成 x86 / arm 两个包到 dist/fnos/
make fpk FPK_VERSION=0.2.0   # 指定应用版本
make fpk SIGN=1              # 用已导入的开发者证书签名（上架用）
```

产物是 `dist/fnos/tv-hub_<version>_x86.fpk` 和 `..._arm.fpk`，在应用中心手动安装即可。
首次启动会在数据共享目录 `tv-hub/data` 里自动生成 `config.yaml`（SQLite 和 APK 暂存也在
这个共享目录），Web 端口 `8026`；应用本身不设访问密码，通过飞牛统一网关访问时由 fnOS
校验 NAS 登录态。
桌面入口走 fnOS 统一网关：服务在安装目录的 `app.sock` 监听，公开路径是 `/app/tv-hub`，
因此通过飞牛域名/官方中继访问时地址形如 `https://<你的飞牛域名>/app/tv-hub`。
桌面入口默认只对管理员可见；如果已安装同名旧包，先卸载或用 `make fpk TVHUB_APPNAME=...` 换名。
打包细节和运行时约定见 [packaging/fnos/README.md](packaging/fnos/README.md)。

### 在电视 / 盒子上开启 ADB

1. 设备设置 → 关于 → 连续点击「版本号」开启开发者选项。
2. 开发者选项 → 打开「USB 调试」/「网络调试」（不同厂商叫法不同）。
3. Android 11+ 的无线调试：
   - 点「使用配对码配对设备」，电视上显示 IP、配对端口和 6 位配对码；
   - Web 页「添加设备」里填 **地址 = 无线调试主页面上的 IP:端口**，并填配对端口 + 配对码。
4. 老设备 / 盒子：打开网络调试，或先接 USB 执行 `adb tcpip 5555`，地址填 `IP:5555`。
5. 连接时电视可能弹出「允许 USB 调试」，点允许（可勾选「一律允许」）。

服务跑在 Docker 里，使用 host 网络，ADB server 在容器内自启（`$HOME/.android`），不需要宿主机装 adb；
fnOS 原生包自带 adb 并在应用用户的 HOME 下启动 ADB server（端口 5038，避免和宿主机冲突）。

## 版本选择规则（硬编码关键字）

设备 `abilist` 是有序的（首选在前，例如 `arm64-v8a,armeabi-v7a,armeabi`）。规则在
`internal/selector`：

1. 只在 Release 的 `.apk` 资产里选（`.sha256`、`.zip`、`.exe` 等忽略）。
2. 文件名含 `arm64` / `aarch64` / `armv8` / `v8a` → arm64；含 `armeabi-v7a` / `armeabi` /
   `armv7` / `arm32` / `v7a` → armv7；`x86_64` / `x64` / `amd64` → x86_64；`x86` / `i386` /
   `i686` → x86。
3. 与设备 ABI 完全匹配的优先；没有则按设备 `abilist` 顺序找兼容项；`universal` / `noarch`
   或未标注 ABI 的单个 APK 作为兜底；明确标注了不兼容 ABI 的资产不会被选中。
4. 同一优先级有多个候选时标记为歧义，默认取文件名字母序第一个；勾选 AI 的应用交给模型决定。
5. 应用的可选「资产关键词过滤」会先缩小候选（例如填 `TV`、`arm64`）。

`arm64` 设备可以装 `armeabi-v7a` 包（Android 支持 32 位），但不会反过来。文件名同时包含多个
ABI 的包按通用包处理。

## AI 选择安装包

在「设置」里启用 AI 并填 OpenAI 兼容端点（如本机 cliproxy `http://127.0.0.1:8317/v1`）；
保存后可以点「测试 AI 连接」。给某个应用勾选「AI 选择安装包」后，检查更新时会把设备信息、Release tag
和资产列表发给模型，要求只从资产列表里返回一个 JSON：

```json
{"asset":"App_2.4.7_arm64-v8a.apk","reason":"设备 ABI 为 arm64-v8a，匹配该包"}
```

返回值必须是列表里真实存在的 `.apk`，否则视为失败并回退到关键字规则。失败原因会写在应用的
`selection_reason` 里。

## 更新判定

- 优先看应用记录的 `installed_release_tag`（app-hub 自己装过哪个 Release tag）。
- 否则把 Release tag 与设备上读到的 `versionName` 比较（`v1.2.3`、`1.2.3`、`release-1.2.3`
  都能识别；能解析成版本号时按版本比较，日期型 tag 不做数值比较）。
- 全新安装（app-hub 没装过）且版本号无法对应时，会显示有更新，安装一次后以 `installed_release_tag`
  为准。

## API 摘要

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `/healthz` | 状态、版本、设备/监控数量 |
| GET/POST | `/api/devices` | 列出 / 添加设备（`name`、`address`、`pair_port`、`pair_code`） |
| POST | `/api/scan-lan` | 扫描局域网（`cidr` 可选，留空自动识别网段；`port` 默认 5555） |
| POST | `/api/devices/{id}/refresh` | 重新连接并读取设备信息 + 应用列表 |
| POST | `/api/devices/{id}/disconnect` | 断开 ADB |
| POST | `/api/devices/{id}/install-upload` | 上传 `.apk`（multipart 字段 `apk`）并安装到设备 |
| POST | `/api/devices/{id}/install-github` | 从 GitHub 仓库 / Release / APK 链接选择并安装（`link`、`asset_filter`、`use_ai`、`auto_update` 默认 `true`：加入自动更新） |
| DELETE | `/api/devices/{id}` | 删除设备及其应用配置 |
| GET | `/api/devices/{id}/apps` | 设备应用列表（含监控配置与状态） |
| PUT | `/api/apps/{id}` | 更新监控配置：`monitor_enabled`、`repo`、`use_ai`、`auto_install`、`asset_filter` |
| POST | `/api/apps/{id}/check` | 立即检查一个应用的 Release |
| POST | `/api/apps/{id}/install` | 下载并安装当前选中的资产（异步） |
| GET | `/api/monitored` | 所有已监控应用（带设备名） |
| POST | `/api/check-all` | 后台检查全部已监控应用 |
| GET | `/api/jobs` | 正在运行的任务：app id → 阶段 |
| GET/PUT | `/api/settings` | 代理、AI、检查间隔 |
| POST | `/api/settings/test-ai` | 测试 AI 连接 |

## 目录结构

```
cmd/apphub/           入口
internal/adb/         adb 命令封装（pair/connect/shell/install）
internal/device/      设备信息与 dumpsys package 解析
internal/github/      releases.atom / expanded_assets 解析、下载
internal/selector/    ABI 关键字规则
internal/ai/          OpenAI 兼容接口的资产选择
internal/monitor/     检查/安装引擎与定时任务
internal/store/       SQLite（设备、应用、设置）
internal/web/         HTTP API 与内嵌前端
```

## Docker 运行

`make docker-build` 会生成 `app-hub:latest`。镜像里包含 adb，运行时需要挂载配置和数据目录，
并使用 host 网络访问局域网里的电视盒子：

```sh
docker run -d --name app-hub --restart unless-stopped \
  --network host \
  -v /path/to/config.yaml:/app/config.yaml:ro \
  -v /path/to/data:/app/data \
  app-hub:latest
```

`config.yaml` 里的 `storage.path` / `downloads_dir` 指向 `/app/data/...` 即可。

也可以直接安装 fnOS 原生包（见上文「飞牛 fnOS 应用包」），不需要 Docker 和宿主机 adb。

## 注意

- ADB 端口（5555 / 无线调试端口）只在局域网使用，不要把设备调试端口暴露到公网；Web 页本身
  不设访问密码，不要直接映射到公网，局域网外访问请走飞牛统一网关或加反向代理认证。
- 系统应用通常不能通过 `adb install -r` 覆盖更新（签名不一致），建议监控用户安装的应用。
- 只支持单个 `.apk` 资产；`.zip` / `.apk`+split APK 不自动安装，需要时请在应用配置里用资产关键词
  选中可用的单 APK。
- 下载的 APK 暂存在 `downloads_dir`，安装成功后删除；失败时保留以便重试。
