<div align="center">

# SlimKVM

**基于 Rockchip RK3506G2（128 MB 内存）的超紧凑开源 KVM-over-IP 系统**

[**官方网站：SlimKVM.net**](https://slimkvm.net) · [**固件与发行版下载 (Releases)**](https://github.com/Oriuguisu/SlimKVM/releases) · **硬件开源：已发布于 OSHW**（详见 [SlimKVM.net](https://slimkvm.net)）

[English](README.md) | **简体中文**

[![License: MITNC-1.0](https://img.shields.io/badge/License-MIT%20%2B%20NO%20CLAUDE%20(MITNC--1.0)-blue.svg)](LICENSE)
[![SoC: RK3506G2](https://img.shields.io/badge/SoC-Rockchip%20RK3506G2%20(3x%20Cortex--A7)-0091bd.svg)](https://slimkvm.net)
[![RAM: 128MB SiP DDR3](https://img.shields.io/badge/RAM-128%20MB%20DDR3-success.svg)](https://slimkvm.net)
[![Website: SlimKVM.net](https://img.shields.io/badge/Website-SlimKVM.net-64a0ff.svg)](https://slimkvm.net)

</div>

---

**SlimKVM** 是一套专为超小体积 **Rockchip RK3506G2** 主控（`3 核 ARM Cortex-A7 @ 1.5 GHz`，`32 位 armv7l`，SiP 内封 `128 MB` DDR3）与 **MacroSilicon MS2109** HDMI 采集芯片深度定制的免代理（Agentless）**KVM-over-IP** 固件及软件系统。

无需在被控主机上安装任何软件，整套 BIOS 级远程画面、数字音频、USB 键鼠模拟、ATX 电源控制、数 GB 级系统镜像流式挂载，以及浏览器与被控机双向虚拟 U 盘传文件能力，全部运行在 **不足 50 MB 闪存占用** 与 **128 MB 内存** 之内。

> **仓库范围说明：** 本仓库仅包含 **SlimKVM 前后端软件源码、ARMv7 NEON H.264 编码器、MS2109 EEPROM 定制固件及工具、以及 RK3506G2 Linux 6.1 / Buildroot 板级 BSP 配置**。硬件原理图、6 层 RK3506G2 核心板 + 4 层 MS2109 采集/ATX 副板 PCB 及 3D 外壳文件已独立开源发布在 **OSHW** 开源硬件平台，请访问官方网站 **[SlimKVM.net](https://slimkvm.net)** 获取。

---

## 核心特性

- **双引擎超低延迟视频流（`MJPEG` + `H.264` MSE / `WebRTC`）**
  - **零拷贝 MJPEG 直推**：纯系统调用封装 32 位 V4L2 `MMAP` + `epoll`，最高支持 `1920×1080 @ 30 fps` 与 `1280×720 @ 60 fps` 低延迟画面传输。
  - **双线程 ARMv7 NEON H.264 引擎 (`slimkvm-h264`)**：自研双线程 `libjpeg-turbo` 保序流水线解码 + `x264` NEON 编码，采用 2 秒短 GOP、原生 HDMI Limited-Range 色彩还原、动态帧耗时自适应 QP 以及防卡顿 MSE 缓冲控制（稳定支持 `720p @ 30 fps`、`1080p @ 15 fps`）。
  - **主控与分享异构混流**：内置锁相 Bresenham 整数抽帧器，支持主控台以 `MJPEG @ 60 fps` 极速操控的同时，外部分享链接以单一编码器实例独立输出低带宽 `H.264 @ 30 fps`。
- **HDMI 实时音频传输**
  - 采集 MS2109 UAC 数字音频并通过 WebSocket 低延迟推送至浏览器 WebAudio 播放，内置设备掉线自恢复及静音/音量调节。
- **硬件级 USB OTG 复合键鼠与沉浸式悬浮全屏 UI**
  - 基于 Linux `configfs` 模拟标准 USB 键盘（`/dev/hidg0`）与绝对/相对坐标 USB 鼠标（`/dev/hidg1`，`0–32767` 高精度映射、长按拖拽、滚轮同步）。
  - 支持零延迟本地准星光标与远程光标切换、`Shift + Esc` 释放捕获、带修饰键锁定的屏幕虚拟键盘、远程剪贴板文本自动键入，以及类 RDP 风格的网页/系统全屏顶部自动隐藏悬浮控制条。
- **零板载存储占用的双 LUN 虚拟介质（纯 Go 原生 NBD）**
  - **LUN 0 — 在线 ISO / IMG 虚拟光驱**：镜像文件完全保留在浏览器本地，通过 `File.slice()` 按需分块流式回传至 Go 内核态 `NBD` 块设备驱动——**不向 KVM 闪存或内存写入任何镜像文件**，直挂数 GB 的 Windows / Linux 安装盘。
  - **LUN 1 — 在线 2 GB 双向共享虚拟 U 盘**：前端内置 `virtualFat32.ts` 即时合成 `2.0 GiB` 稀疏 MBR + FAT32 + UTF-16LE 长文件名（VFAT LFN）块设备与 8 KB 写时复制（CoW）簇表。浏览器拖入文件即可在被控机 `SLIMKVM` U 盘内直接读取；被控机拷入 U 盘的文件亦会自动识别并可在网页端一键下载。
- **光耦隔离 ATX 电源与状态灯控制**
  - 基于 Linux `GPIO_V2_LINE_*` 字符设备接口（`/dev/gpiochip0`），20 ms 边沿检测实时推送 `PWR_LED` / `HDD_LED` 状态，支持短按开关机、长按强制关机与硬件重启。
- **多用户安全、细粒度分享链接与 API 密钥**
  - 掉电安全的原子文件写入（`.tmp` + `fsync` + `rename`）+ `bcrypt` 哈希存储，网页端支持在线修改用户名/密码、多用户增删管理、`sk_...` API 密钥（`X-API-Key`），以及带有效期和独立权限开关（画面、键鼠、音频、剪贴板、在线光驱、共享 U 盘、ATX 电源、允许 MJPEG、允许改分辨率）的临时分享链接。
  - 内置**纯 Go 零外部依赖的 mDNS（`http://slimkvm.local:8080`）、DNS-SD、LLMNR（`http://slimkvm:8080`）与 DHCP 主机名自动注册**，插上网线无需进路由器查 IP 即可在局域网浏览器直连。
  - 内置 **简体中文 / English / 日本語** 三语界面实时切换。

---

## 系统架构

```text
┌───────────────────────────────────── 浏览器前端 ─────────────────────────────────────┐
│  React 18 + Ant Design 5 + TypeScript + Vite                                        │
│  ├─ VideoCanvas：MJPEG / H.264 fMP4 (MSE) / WebRTC + 本地准星光标 + 沉浸全屏悬浮栏    │
│  ├─ WebAudio 实时音频 · HID 键码与绝对坐标映射 · 屏幕虚拟键盘 · 远程剪贴板            │
│  ├─ 在线虚拟光驱 (File.slice <-> WebSocket)                                          │
│  └─ 2 GiB 在线双向共享 U 盘 (浏览器实时合成稀疏 FAT32 + CoW 簇表 <-> WebSocket)       │
└──────────────────────────────────────────┬──────────────────────────────────────────┘
                                           │ HTTP / WebSocket (JWT / 分享 Token / X-API-Key)
┌──────────────────────────────────────────▼──────────────────────────────────────────┐
│  SlimKVM 后端 (纯 Go 静态编译 armv7l)  +  slimkvm-h264 (C / ARMv7 NEON 协处理器)      │
│  ┌─────────────┬──────────────┬───────────┬──────────────┬────────────────────────┐ │
│  │ V4L2 采集   │ MJPEG / fMP4 │ UAC 音频  │ HID 与 GPIO  │ 纯 Go 双通道 NBD 引擎  │ │
│  │ 32 位 ABI   │ Pion WebRTC  │ ALSA PCM  │ ATX 电源控制 │ /dev/nbd0 & /dev/nbd1  │ │
│  └─────────────┴──────────────┴───────────┴──────────────┴────────────────────────┘ │
└──────────────────────────────────────────┬──────────────────────────────────────────┘
                                           │ ioctl / configfs / ALSA / MTD-UBI
┌──────────────────────────────────────────▼──────────────────────────────────────────┐
│  Linux 6.1.84 (Rockchip RK3506G2 · ThunderBoot 秒级启动 · SPI-NAND UBIFS / TF EXT4) │
│  ├─ USB Host (ff780000.usb)  <── MacroSilicon MS2109 (HDMI 视频 + 音频 + 24C16 EDID)│
│  ├─ USB OTG  (ff740000.usb)  ──> 被控电脑 (HID 键盘 + 鼠标 + LUN0 光驱 + LUN1 U盘)   │
│  ├─ FSPI     (ff488000.spi)  <── 华邦 W25N01GVZEIG (128 MiB QSPI NAND)              │
│  ├─ SDMMC    (ff480000.mmc)  <── MicroSD / TF 卡                                    │
│  └─ GPIO0_C0..C3 & GMAC0     <── ATX 光耦跳线 & 百兆 RMII 以太网 (YT8512C)           │
└─────────────────────────────────────────────────────────────────────────────────────┘
```

### RK3506G2 硬件接口定义

| 子系统 | 控制器 / 引脚 | 规格说明 |
|---|---|---|
| **主控与内存** | Rockchip **RK3506G2** | 3 核 ARM Cortex-A7 @ 1.512 GHz（32 位 `armv7l`），内封 128 MB DDR3 @ 750 MHz（CMA 4 MiB） |
| **板载 SPI NAND** | `ff488000.spi` (`&fspi` CS0) | **华邦 `W25N01GVZEIG`**（1 Gbit / 128 MiB 3.3V QSPI NAND，2 KB 页，128 KB 块，`GPIO2_A0..A5`） |
| **TF / MicroSD** | `ff480000.mmc` (`mmc0`) | 3.3V 4-bit SDHC/SDXC（`max-frequency = 25 MHz`） |
| **HDMI 采集** | `ff780000.usb` (USB 2.0 Host) | 板载 **MacroSilicon MS2109**（`534d:2109`）+ 外挂 `24C16` I2C EEPROM |
| **被控机 USB** | `ff740000.usb` (USB 2.0 OTG) | 复合 Gadget：`hid.keyboard`、`hid.mouse`、`mass_storage.usb0/lun.0`（光驱）及 `lun.1`（可读写 U 盘） |
| **以太网 (`eth0`)** | `gmac0` (RMII，SoC 输出 50 MHz) | 裕太微 **YT8512C** PHY（MDIO 地址 `0`） |
| **ATX 电源/状态灯** | `gpiochip0` (`GPIO0_C0..C3`) | Pin `16`: `HDD_LED`（入）· Pin `17`: `PWR_LED`（入）· Pin `18`: `RES_SW`（出）· Pin `19`: `PWR_SW`（出） |
| **调试串口** | `ff0a0000.serial` (`UART0`) | **`115200 8N1`**（`ttyS0`） |

---

## 快速上手与固件刷写指南

请前往 [**GitHub Releases**](https://github.com/Oriuguisu/SlimKVM/releases) 下载最新预编译固件。SlimKVM 同时支持 **板载 128 MB SPI NAND 免卡启动** 与 **TF / MicroSD 卡启动** 两种方式。

### 1. 烧录 MS2109 EEPROM 固件（仅首次焊接 DIY 空板时需要）

如果是自行打样焊接的空板，请使用编程器将 [`SlimKVM-v1.0.0-MS2109-EEPROM-1080p60.bin`](firmware/MS2109_SlimKVM_1080p.bin)（`1,759 字节`）从地址 `0x0000` 写入 MS2109 旁边的 `AT24C16` EEPROM。烧录后被控机默认识别显示器名称为 `SlimKVM`，原生首选分辨率为 **`1920×1080 @ 60 Hz`**。

### 2A. 方式一：TF / MicroSD 卡启动（最简单）

1. 下载 **`SlimKVM-v1.0.0-RK3506G2-SDCard.img.xz`**。
2. 使用 **[balenaEtcher](https://etcher.balena.io/)**、**[Rufus](https://rufus.ie/)**、**Raspberry Pi Imager** 或 `dd` 直接将该 `.img.xz` 刷入任意 `>= 512 MB` 的 TF 卡（无需手动解压）：
   ```bash
   xz -dc SlimKVM-v1.0.0-RK3506G2-SDCard.img.xz | sudo dd of=/dev/sdX bs=4M status=progress conv=fsync
   ```
3. 插入 TF 卡，接上网线、HDMI 与被控机 USB OTG 线后上电即可启动。

### 2B. 方式二：板载 SPI NAND 启动（华邦 `W25N01GVZEIG`）

> **重要提示：** SPI NAND 请务必通过 **瑞芯微 USB MaskROM 模式** 刷入 `update.img`，**不要**用外部编程器直接裸写 `.img`，以便由芯片端运行的 `MiniLoaderAll.bin` 自动建立多副本 `RKNS` 启动头、开启片内 ECC 并处理出厂坏块表（`BBT`）。

1. 下载 **`SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img`**。
2. **进入 USB MaskROM 模式**：
   - **拔出板卡上的 TF 卡**；
   - 全新空片 `W25N01GVZEIG` 在无 TF 卡时，用数据线将板卡 **USB OTG 口** 连至电脑即可自动进入 MaskROM 模式（`VID_2207 PID_350F`）；若片内已有旧固件，按住板载 `BOOT/MASKROM` 键（或上电瞬间短接 FSPI `CLK` 对地）再插电。
3. 使用 **瑞芯微开发工具 (`RKDevTool`)** 或 Linux **`upgrade_tool`** 一键刷写：
   - **Windows (`RKDevTool`)**：确认底部显示 **“发现一个MASKROM设备”** -> 切至 **“升级固件”** 页签 -> 点击 **“固件”** 选择 `SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img` -> 点击 **“升级”**。
   - **Linux (`upgrade_tool`)**：
     ```bash
     sudo upgrade_tool uf SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img
     ```
4. 刷写完成后板卡自动从 SPI NAND 冷启动进入 Linux `6.1.84`（`ubi0:rootfs` 可读写 UBIFS 分区，剩余可用空间 > 50 MB）。

### 3. 默认访问地址与登录信息

- **网页控制台**：**`http://slimkvm.local:8080`** *（也可直接访问 `http://<板卡DHCP获取的IP>:8080`，Windows 下还支持 `http://slimkvm:8080`）*
  - 默认账号：`admin`
  - 默认密码：`admin` *（首次登录后请立即点击右上角 **「账户与安全」** 修改用户名与密码！）*
- **SSH 终端（`Dropbear`，端口 `22`）**：
  - 默认账号：`root`
  - 默认密码：`rockchip` *（提示：Dropbear 未内置 `sftp-server`，传文件请用 `scp -O` 或 `ssh` 管道。）*

---

## 从源码编译

### 环境依赖

- **Go** `1.23+`
- **Node.js** `20+` 与 `npm`
- *（可选，编译 `slimkvm-h264`）*：`arm-linux-gnueabihf-gcc` 交叉工具链及 ARMv7 `libturbojpeg`、`libx264`
- *（可选，构建整机固件镜像）*：Rockchip RK3506 Linux 6.1 Buildroot SDK（详见 [`bsp/rk3506/README.md`](bsp/rk3506/README.md)）

### 编译命令

```bash
# 1. 本地编译（前端构建 + 当前平台后端二进制 -> bin/slimkvm）
make all

# 2. 交叉编译至 RK3506G2（32 位 ARMv7 -> bin/slimkvm-armv7）
make cross-build

# 3. 交叉编译 ARMv7 NEON H.264 编码协处理器（-> bin/slimkvm-h264）
make encoder CC=arm-linux-gnueabihf-gcc SYSROOT=/path/to/armhf/sysroot

# 4. 打包独立部署升级包（-> dist/slimkvm-armv7.tar.gz）
make dist
```

### 免重刷固件在线升级运行中的板卡

```bash
tar -xzf SlimKVM-v1.0.0-linux-armv7-app.tar.gz
tar -cf - -C slimkvm slimkvm slimkvm-h264 setup-gadget.sh web | \
  ssh root@<板卡IP> "/etc/init.d/S95slimkvm stop; tar -xf - -C /opt/slimkvm && sync && /etc/init.d/S95slimkvm start"
```

---

## 目录结构

```text
SlimKVM/
├── cmd/slimkvm/            # Go 后端入口（Gin 路由 + 静态资源托管）
├── internal/
│   ├── api/                # 细粒度权限校验中间件
│   ├── audio/              # ALSA UAC 音频采集与 WebSocket 实时广播
│   ├── atx/                # Linux GPIO v2 字符设备 ATX 电源控制与状态灯轮询
│   ├── auth/               # 原子写入 bcrypt 用户库、JWT 签发与 sk_ API 密钥管理
│   ├── config/             # YAML 配置加载器
│   ├── hid/                # 非阻塞 USB HID 键盘与绝对/相对坐标鼠标驱动
│   ├── mdns/               # 纯 Go mDNS (slimkvm.local)、DNS-SD 与 LLMNR 局域网零配置发现服务
│   ├── share/              # 临时分享链接管理与独立权限模型
│   ├── storage/            # 本地 ISO 上传与挂载管理
│   ├── video/              # 32/64 位 V4L2 采集、MJPEG 分发、H.264 fMP4 封装与 Pion WebRTC
│   ├── vmedia/             # 纯 Go Linux NBD 驱动：在线虚拟光驱 (LUN0) 与双向共享 U 盘 (LUN1)
│   └── ws/                 # HID 实时键鼠输入 WebSocket 处理
├── encoder/                # 双线程 libjpeg-turbo + x264 ARMv7 NEON 编码器源码 (slimkvm-h264.c)
├── web/                    # React 18 + Ant Design 5 + TypeScript 前端（含 virtualFat32.ts）
├── firmware/               # MS2109 定制 1080p60 EEPROM 固件及 EDID/校验和 Python 工具
├── deploy/rk3506/          # 板端默认 config.yaml、双 LUN setup-gadget.sh 及 init.d 自启脚本
├── bsp/rk3506/             # Linux 6.1 设备树、内核配置片段、Buildroot 配置与分区表
└── scripts/                # 幂等 POSIX USB OTG Composite Gadget 初始化脚本
```

---

## 安全建议

- 为节省 128 MB 内存开销，SlimKVM 默认监听 `:8080` 明文 HTTP。**切勿将 8080 端口直接暴露于公网**——跨网远程访问请配合 **Tailscale / WireGuard / ZeroTier** 组网，或置于 **Caddy / Nginx** HTTPS 反向代理之后。
- 刷机首次上线后，请第一时间在网页右上角 **「账户与安全」** 修改默认 `admin` 密码，并通过 SSH 执行 `passwd` 修改 `root` 密码。
- 在线虚拟光驱、双向共享 U 盘与键鼠功能等同于被控机的物理 USB 接口访问权，创建外部分享链接时请按最小权限原则勾选功能。

---

## 开源协议

本项目采用 **MIT + NO CLAUDE License (`MITNC-1.0`)** 协议发布（`SPDX-License-Identifier: LicenseRef-MITNC-1.0`），完整授权条款与排除声明请参阅 [LICENSE](LICENSE)。

- 官方网站：**[https://slimkvm.net](https://slimkvm.net)**
