# AirShutter

**简体中文** | [English](README_EN.md)

**无需数据线，通过 Wi-Fi 查相机快门数（开源免费 / 跨平台单文件）**  
**Cable-free Camera Shutter Counter over Wi-Fi (Open-source, Free, Single Binary)**

> 🌐 **官方在线工具站（中国大陆直连访问）**：[https://www.minilove.cc/](https://www.minilove.cc/)  
> 支持全品牌相机型号快门查询导航、佳能 Wi-Fi 免线直查、索尼/富士/尼康/佳能 R 系传原图秒查、快门寿命健康度验机卡与 CMOS 灰尘/坏点检测。

AirShutter 专为**“照片里不写快门数、传统必须插数据线才能查看”**的佳能相机打造。**无需拍照片、也无需上传原图到任何网站**，直接通过相机自带 Wi-Fi（PTP/IP ISO-15740 协议）只读读取机身内部真实的快门与反光板次数，无需数据线、无需安装驱动或官方 SDK，零 CGO 依赖，支持 Windows / macOS / Linux 单文件运行。

---

## 支持与兼容机型 / Supported Cameras

> 佳能从 DIGIC 6/7/8 代开始不再将快门数写入照片 EXIF，“上传照片查快门”的网站对以下机型均无效；只要机身自带 Wi-Fi，即可尝试使用 AirShutter 直接无线读取（更晚近的 DIGIC X 新机如 R5/R6 II/R8 等建议先用 `probe` 探测确认）。

| 类别 / Category | 机型列表 / Models | 状态 / Status | 说明 / Notes |
| :--- | :--- | :--- | :--- |
| **已真机实测** | **Canon EOS 77D** (固件 `3-1.0.2`, DIGIC 7) | ✅ **实测精确** | 快门 (`0x1001`) + 反光板 (`0x100B`) 均通过拍照差值核验 (`+15` / `+11`) |
| **入门 / 进阶单反** | 750D、760D、800D、850D、200D、200D II、1500D、3000D | 🧪 高概率兼容 | 自带 Wi-Fi 且同代架构，支持 24 位大快门数（突破 65,535 上限，最高 1,677 万次） |
| **中高端单反** | 70D、80D、90D、6D、6D Mark II、5D Mark IV | 🧪 高概率兼容 | 5D4 地址已验证；6D / 70D (DIGIC 5+) 已内置 `0xD1AC` 自动回退读取 |
| **佳能微单** | M5、M6、M6 II、M50、M50 II、M100、M200、EOS R (初代) | 🧪 待众包实测 | 无反光板机型自动隐藏反光板与实时取景占比，仅展示快门计数 |
| **新款 R 系专微** | R5、R6、R6 II、R7、R8、R10、R50、R100、RP、R3 | ℹ️ 照片含计数 | 该批机型直出 JPG / CR3 底层 `CameraInfo` 已含总曝光计数（亦可尝试 `probe` 探测） |
| **暂不支持** | 无 Wi-Fi 老机身（如 5D3、700D、60D）及其他品牌 | — 暂不支持 | 无内置无线模块，需通过传统 USB 数据线方式读取 |

> 欢迎以上兼容机型机主通过 `--dump-log` 导出脱敏报告并提交 Issue 协助将状态升级为 ✅ 已实测！

---

## 安全声明 / Hardware Safety Statement

佳能 `0x9052` / `0x9053` 工厂通道同时包含危险的写入指令（如 `MonWrite`、`FA_SetProperty`、`FA_SetCalendar`），畸形报文也可能导致 `Err 70`。**AirShutter 严格遵守以下只读安全红线：**

1. **严格只读白名单**：代码内仅允许构建并发送 `MonOpen`、`MonReadAndGetData`、`MonClose` 三条只读指令，任何非白名单指令会在发包前被直接拦截报错（见 `pkg/canon/factory.go` 与单元测试）。
2. **零写入 / 零盲扫**：绝对不包含任何写入、校准或未知 opcode 扫描逻辑。
3. **优雅退出**：无论读取成功或超时，均通过 `defer` 自动发送 `MonClose` 并正常关闭 PTP 会话。

---

## 快速开始 / Quick Start

### 1. 相机 Wi-Fi 设置（5 步连入同一路由器）
1. 打开相机菜单点进 **Wi-Fi 功能**（此时会先看到历史连接设备界面），点击屏幕右侧的**向右箭头**进入连接新设备界面，选择 **笔记本电脑图标**（连接至计算机）。
2. 点击 **注册要连接的设备**。
3. 在 Wi-Fi 列表里选择**家里/办公室同一个路由器 Wi-Fi**（让相机和电脑处于同一局域网，电脑可保持正常联网），输入密码连接。
4. 点击 **开始配对设备 → 确定**。
5. 当相机屏幕显示 **“正在进行与计算机的连接 / 启动计算机上的 EOS Utility”** 时，回到电脑打开 AirShutter 即可（注：相机停留在该界面约 1～2 分钟无连接会自动省电退出，建议先在电脑打开 AirShutter）。

### 2. 一键网页界面（推荐小白 · v0.4.2 全项验机）
直接双击运行 `airshutter`（或在终端执行 `./airshutter`），会自动打开本地网页界面（支持中英文自动切换）：
- 点击 **自动扫描相机**（被动 mDNS 发现，不惊动相机、不触发 Err 11）→ **一键全项验机**；
- 一次读出：**快门次数 (`0x1001`，完整 24 位解码，解决超过 65,535 次高快门溢出问题，最高支持 1,677 万次)**、**反光板次数 (`0x100B`) + 实时取景/视频拍摄占比**、**扩展总计数 (`0x1015`)**、**历史异常快门快照防篡改核验 (`0x1198`)**、**当前挂载镜头型号**、**机身温度/电量/SD 卡槽状态**，并支持 `EOS 6D / 70D` 等老机型 `0xD1AC` 自动回退与**界面临时明文核对机身底码**；
- 支持点击 **保存验机卡片 PNG**，直接生成带完整验机参数与脱敏序列号的高清验机截图；
- 支持一键查看/复制脱敏诊断日志。

### 3. 命令行模式 (CLI)
```bash
# 1) 仅探测连通性与支持的指令（100% 标准 PTP，不触发工厂通道）
./airshutter probe --ip 192.168.31.7 --dump-log 77d_probe.txt

# 2) 全维度只读验机（自动扫描 IP，输出快门/反光板/镜头/SD卡/异常日志）
./airshutter inspect --dump-log 77d_inspect.txt

# 3) 交互式拍 5 张差值核验（适配新机型时使用）
./airshutter read --ip 192.168.31.7 --verify-diff --dump-log verify.txt
```

---

## 致谢与协议参考 / References
- [mvisonneau/openshuttercounter](https://github.com/mvisonneau/openshuttercounter) (`docs/PROTOCOL.md` & `pkg/manufacturers/canon`, MIT License)
- CIPA DC-005-2005 (PTP/IP)
