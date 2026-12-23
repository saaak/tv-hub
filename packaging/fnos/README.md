# 飞牛 fnOS 应用包（fPK）

把 app-hub 打成原生 fnOS 应用 TVHub：包里直接带 Go 静态二进制、adb 及所需共享库，
不依赖 Docker，也不需要宿主机安装 adb。装好后在应用中心启动，桌面会出现 TVHub 入口。

## 打包

需要本机有 `fnpack`（飞牛应用开发工具）、`curl`、`dpkg-deb` 和 Docker（Go 交叉编译由仓库的
`make cross` 在容器里完成）。

```sh
make fpk                       # 默认版本 0.2.3，应用名 tv-hub，使用已导入证书签名
make fpk FPK_VERSION=0.2.0     # 指定版本
make fpk SIGN=0                # 仅本地调试的无签名包
make fpk TVHUB_APPNAME=myhub   # 换应用名，避免和已安装的旧包冲突
```

产物在 `dist/fnos/`：

- `tv-hub_<version>_x86.fpk`：x86_64 设备
- `tv-hub_<version>_arm.fpk`：ARM64 设备

原生包按 `manifest.platform` 区分架构，所以两种架构分开打。`make fpk` 会先执行 `make cross`
生成 `dist/apphub-linux-{amd64,arm64}`，再由 `build.sh` 调用 `fetch-adb.sh` 从 Debian 仓库
下载固定版本（`adb 34.0.5`，校验 SHA256）的 adb 及缺失共享库，最后用 `fnpack build` 打包。
准备好的 adb 放在 `.cache/fnos-adb/`。

## 包内容

```
common/                     # 两个架构共用的包内容
  app/server/tvhub          # 打包时拷入的 Go 二进制
  app/server/adb            # 固定版本 adb（x86 / arm 分别拷入）
  app/server/lib/           # adb 需要的 android 库、libprotobuf、libusb 等
  app/server/config.yaml    # 首次启动的配置模板（带占位符）
  app/ui/                   # 桌面入口 + 图标
  cmd/main                  # 启停/状态脚本
  config/privilege          # 以包用户 tvhub 运行
  config/resource           # 声明数据共享目录 __APPNAME__/data
  ICON.PNG / ICON_256.PNG   # 应用中心图标
manifest.tpl                # 清单模板，build.sh 填入应用名/版本/平台
build.sh                    # 组装并调用 fnpack build
fetch-adb.sh                # 下载固定版本 adb 与库，校验 SHA256
```

## 运行时行为

- 首次启动时，`cmd/main` 在数据共享目录生成 `config.yaml`：

  - `storage.path` 指向共享目录下的 `apphub.db`，APK 暂存/上传目录也在共享目录内
  - `adb.binary` 指向安装目录里自带的 adb；`LD_LIBRARY_PATH` 指向同目录的 `lib/`
  - Web/API 监听 `8026`；ADB server 使用 `ANDROID_ADB_SERVER_PORT=5038`，状态放在应用用户的
    HOME（`TRIM_PKGHOME`）下，避免与宿主机或其他应用的 adb 冲突
  - AI 选择安装包、出站代理、检查间隔可以直接在网页「设置」页修改，保存即生效；其余配置
    可在文件管理器的「TVHub 数据」共享目录里修改 `config.yaml`，然后在应用中心
    停止再启动生效。

- 数据共享目录由 `config/resource` 声明为 `tv-hub/data`，运行时会通过
  `TRIM_DATA_SHARE_PATHS` 传给脚本。用户可以在文件管理器里看到它，直接备份 `apphub.db`
  和 `config.yaml`。
- 应用以专用包用户 `tvhub` 运行；进程绑定 `8026`。`manifest` 里声明了端口，
  启动前 fnOS 会检查占用（需要 fnOS 1.2.1200 及以上）。
- 桌面入口使用飞牛统一网关：`app/ui/config` 声明
  `gatewayPrefix=/app/tv-hub`、`gatewaySocket=app.sock`，`cmd/main` 启动时把
  `${TRIM_APPDEST}/app.sock` 和 `/app/tv-hub` 传给服务。通过飞牛域名或官方中继访问时
  使用 `https://<飞牛域名>/app/tv-hub`，不需要给 `8026` 单独做公网映射。
- 桌面入口默认只对管理员可见（`allUsers=false`），通过飞牛统一网关访问时由 fnOS 校验
  NAS 登录态；应用本身不设访问密码，打开即可使用。
- adb 首次连接某台设备时，需要电视/盒子上确认「允许 USB 调试」；应用用户的 adb 密钥保存在
  应用数据目录对应的 HOME 中，不跟随 Docker 版的 `adb/` 目录。

## 安装

在飞牛 fnOS 应用中心选择手动安装 fPK，上传对应的架构包即可。`make fpk` 默认使用本机
已导入的开发者证书（`fnpack cert status` 可查看，首次需按
[应用签名](https://developer.fnnas.com/docs/quick-started/app-signing/) 导入）签名；
`SIGN=0` 打出的未签名包只用于本地调试，应用中心会提示缺少可信签名信息。

> 如果 NAS 上已经运行着占用 `8026` 的旧包装或容器（例如 Docker 版的 app-hub），先停掉
> 或卸载它再启动本应用，否则端口检查会阻止启动；需要并存时用 `make fpk TVHUB_APPNAME=...`
> 换应用名，并同步调整端口配置。
