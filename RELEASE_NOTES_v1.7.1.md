# 云桥（熙楠）v1.7.1

优化「本地视频渲染组件」在国内的下载速度。

- FFmpeg 改为优先从云桥下载站 `https://index.velyn65.com/download/ffmpeg-win64-essentials.zip` 下载。该压缩包只保留 `bin/ffmpeg.exe`、`bin/ffprobe.exe` 和 LICENSE，去掉 ffplay 与文档，体积比官方 essentials 包更小。
- 若自建源不可用，仍依次回退到 gyan.dev 官方 essentials 包和 BtbN 的 GitHub 构建。
- `get-pip.py` 同样优先从 `https://index.velyn65.com/download/get-pip.py` 下载，失败时回退到 `https://bootstrap.pypa.io/get-pip.py`。
