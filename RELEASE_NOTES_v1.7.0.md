# 云桥（熙楠）v1.7.0

新增按需下载的「本地视频渲染组件」，支持在 Codex 中一键具备 Python 视频剪辑与 MP4 渲染环境。

- 新增「本地视频渲染组件」管理面板（主界面顶部「视频组件」入口及「设置 -> 本地视频渲染组件」），默认不打包进启动器本体，避免安装包膨胀，需要时再一键按需下载安装。
- 一键下载安装便携版 Python 3.11.9（优先使用国内 npmmirror 镜像，自动回退官方源）、自动配置 `python311._pth` 并引导 pip、安装 `opencv-python-headless`、`numpy`、`scipy`、`pillow`（优先使用阿里云/腾讯云等国内 PyPI 镜像并自动回退），以及便携版 FFmpeg（`ffmpeg.exe` 与 `ffprobe.exe`，自动回退备用源）。
- 安装过程提供实时阶段提示与进度条，支持随时取消安装；安装完成后自动执行 Python 视觉库与 FFmpeg 版本校验并持久化组件清单（`manifest.json`），显示各组件版本与磁盘占用。
- 安装完成及每次启动 Codex 前，自动将组件目录注册到当前 Windows 用户环境变量 `PATH`（并广播环境变量变更通知），同时设置 `YUNQIAO_VIDEO_PYTHON` 与 `YUNQIAO_FFMPEG_DIR`，让 Codex 终端可直接调用 `python`、`ffmpeg`、`ffprobe` 与 OpenCV / NumPy / SciPy / Pillow。
- 支持一键「重新检测」、「打开目录」查看安装位置，以及一键「卸载组件」（自动清理磁盘目录与用户 `PATH` 条目，释放空间）。
