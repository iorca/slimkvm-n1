<div align="center">

# SlimKVM

**Ultra-Compact Open KVM-over-IP on Rockchip RK3506G2 (128 MB RAM)**

[**Official Website: SlimKVM.net**](https://slimkvm.net) · [**Releases & Firmware**](https://github.com/Oriuguisu/SlimKVM/releases) · **Open Hardware: Published on OSHW** (see [SlimKVM.net](https://slimkvm.net))

**English** | [简体中文](README_zh.md)

[![License: MITNC-1.0](https://img.shields.io/badge/License-MIT%20%2B%20NO%20CLAUDE%20(MITNC--1.0)-blue.svg)](LICENSE)
[![SoC: RK3506G2](https://img.shields.io/badge/SoC-Rockchip%20RK3506G2%20(3x%20Cortex--A7)-0091bd.svg)](https://slimkvm.net)
[![RAM: 128MB SiP DDR3](https://img.shields.io/badge/RAM-128%20MB%20DDR3-success.svg)](https://slimkvm.net)
[![Website: SlimKVM.net](https://img.shields.io/badge/Website-SlimKVM.net-64a0ff.svg)](https://slimkvm.net)

</div>

---

**SlimKVM** is a self-contained, agentless **KVM-over-IP** firmware and software stack engineered specifically for the ultra-compact **Rockchip RK3506G2** SoC (`3× ARM Cortex-A7 @ 1.5 GHz`, `32-bit armv7l`, `128 MB` on-package DDR3) paired with a **MacroSilicon MS2109** HDMI capture bridge.

Full BIOS-level video, audio, USB keyboard/mouse, ATX power control, multi-gigabyte online ISO mounting, and bidirectional browser-to-host file transfer run cleanly inside **< 50 MB of flash** and **128 MB of RAM**—with zero software installed on the target machine.

> **Repository Scope:** This repository contains the **SlimKVM software stack, ARMv7 NEON H.264 encoder, MS2109 EEPROM firmware/tools, and RK3506G2 Linux 6.1 / Buildroot BSP configurations**. The open-source hardware design (6-layer RK3506G2 core board, 4-layer MS2109 HDMI/ATX daughterboard, and 3D enclosure) is published separately on **OSHW**—visit **[SlimKVM.net](https://slimkvm.net)** for hardware schematics, PCB files, and 3D STEP models.

---

## ARM64 Port: Phicomm N1 / Amlogic A311D / Rockchip RK3568

The SlimKVM software stack (Go server + H.264 encoder + web frontend) is **pure C/Go with zero NEON intrinsics** in the encoder — it cross-compiles cleanly to **ARM64 (aarch64)**. One build (`slimkvm-arm64.tar.gz` from the `build-n1.yml` GitHub Actions workflow) runs on all three boards below. The H.264 encoder uses `libturbojpeg` + `libx264` (software encode — none of these SoCs has a VPU *encoder*).

| Board | SoC | Notes |
| --- | --- | --- |
| Phicomm N1 | Amlogic S905D (meson-gxl) | DWC3 OTG gadget; no ATX GPIO wiring on PCB (atx disabled) |
| Amlogic A311D boards | A311D/SM1 (Cortex-A53+A73) | DWC3 OTG; ATX GPIOs board-specific (atx disabled until wired) |
| RK3568 boards | RK3568 (Cortex-A55) | DWC2/musb-hdrc OTG; ATX GPIOs board-specific (atx disabled until wired) |

**Deploy:** unpack `slimkvm-arm64.tar.gz` to `/opt/slimkvm`, plug an **MS2109** into a USB **host** port (`/dev/video0`), then `/opt/slimkvm/etc/init.d/S95slimkvm start`. Board-specific configs ship alongside the default: `config-a311d.yaml.example`, `config-rk3568.yaml.example` (N1 is the default `config.yaml.example`). Enable the `atx` section only after checking your carrier board's GPIO pinout.

**Encoder threads** (H.264 software encode, `libx264` slice threads): N1 `4`, A311D `6` (4×A53+2×A73), RK3568 `4` — set via `encoder_threads` in the config (default `0` = auto 3, the RK3506G2 baseline). All three SoCs lack a VPU encoder, so the software encoder is the design; more cores = more slice-encode headroom.

---

## Key Features

- **Dual-Engine Low-Latency Video (`MJPEG` + `H.264` MSE / `WebRTC`)**
  - **Zero-Copy MJPEG**: Direct V4L2 `MMAP` + `epoll` pipeline delivering up to `1920×1080 @ 30 fps` and `1280×720 @ 60 fps` over WebSocket.
  - **Parallel ARMv7 NEON H.264 (`slimkvm-h264`)**: Custom 2-thread `libjpeg-turbo` sequence-ordered decoder + `x264` NEON ultrafast encoder with 2-second short GOPs, Limited-Range (`BT.601/709`) color preservation, adaptive QP budget control, and anti-stall MSE buffer management (`720p @ 30 fps`, `1080p @ 15 fps`).
  - **Mixed-Stream Decimation**: Phase-locked Bresenham frame decimator allows the primary admin console to run smooth `MJPEG @ 60 fps` while simultaneous shared-link viewers watch bandwidth-friendly `H.264 @ 30 fps` from a single encoder instance.
- **Real-Time HDMI USB Audio**
  - Captures MS2109 UAC digital audio and streams low-latency PCM frames over WebSocket to WebAudio with automatic device recovery and mute/volume controls.
- **Hardware USB OTG Composite HID & Immersive Fullscreen UI**
  - Emulates standard USB Keyboard (`/dev/hidg0`) and Absolute/Relative USB Mouse (`/dev/hidg1`, `0–32767` coordinate mapping, drag, and scroll wheel) via Linux `configfs`.
  - Local instant crosshair cursor + remote cursor modes, `Shift + Esc` pointer release, on-screen virtual keyboard with sticky modifiers, remote clipboard text typing, and an RDP-style auto-hiding floating HUD in fullscreen/immersive mode.
- **Zero-Storage-Footprint Dual-LUN Virtual Media (Pure-Go NBD)**
  - **LUN 0 — Online ISO / IMG Virtual CD-ROM**: Streams multi-gigabyte OS installer ISOs directly from the user's browser via HTTP/WebSocket range reads (`File.slice()`) into a pure-Go Linux `NBD` (`Network Block Device`) kernel driver—**0 bytes written to KVM flash or RAM**.
  - **LUN 1 — Online 2 GB Bidirectional Shared USB Flash Drive**: Synthesizes a sparse `2.0 GiB` MBR + FAT32 + UTF-16LE VFAT Long-Filename block device (`virtualFat32.ts`) directly inside the browser with an 8 KB Copy-on-Write cluster overlay. Drop files from the browser so the target PC reads them immediately, or save files from the target PC onto the `SLIMKVM` USB drive and download them straight into your browser.
- **Optocoupler ATX Power & LED Control**
  - Linux GPIO character device (`GPIO_V2_LINE_*` ioctl on `/dev/gpiochip0`) monitoring `PWR_LED` and `HDD_LED` in real time (20 ms edge polling) and driving momentary power, force power-off, and reset switches.
- **Multi-User Security, Granular Share Links & API Keys**
  - Crash-safe atomic `bcrypt` user store (`fsync` + `rename`), online username & password management, multi-user administration, `sk_...` API keys (`X-API-Key`), and expiring **Share Links** with independent stream settings and fine-grained permissions (`view`, `hid`, `audio`, `clipboard`, `vmedia`, `udisk`, `atx`, `mjpeg`, `video_ctrl`).
  - Built-in **zero-dependency mDNS (`http://slimkvm.local:8080`), DNS-SD (`_http._tcp.local.`), LLMNR (`http://slimkvm:8080`), and DHCP hostname registration** for instant zero-configuration LAN access without looking up IP addresses.
  - Built-in **English / 简体中文 / 日本語** real-time UI localization.

---

## System Architecture

```text
┌───────────────────────────────────── Web Browser ─────────────────────────────────────┐
│  React 18 + Ant Design 5 + TypeScript + Vite                                          │
│  ├─ VideoCanvas: MJPEG / H.264 fMP4 (MSE) / WebRTC + Local Crosshair + Floating HUD   │
│  ├─ Audio Player (WebAudio) · HID Scancode & Absolute Pointer · Virtual Keyboard      │
│  ├─ Online Virtual CD-ROM (File.slice <-> WS)                                         │
│  └─ 2 GiB Virtual FAT32 Bidirectional Flash Drive (CoW FAT32 + VFAT LFN <-> WS)       │
└───────────────────────────────────────────┬───────────────────────────────────────────┘
                                            │ HTTP / WebSocket (JWT / Share Token / X-API-Key)
┌───────────────────────────────────────────▼───────────────────────────────────────────┐
│  SlimKVM Backend (Pure Go, ARMv7 static binary)  +  slimkvm-h264 (C / ARMv7 NEON)     │
│  ┌─────────────┬──────────────┬───────────┬──────────────┬──────────────────────────┐ │
│  │ V4L2 Capture│ MJPEG / fMP4 │ USB Audio │ HID & GPIO   │ Pure-Go Dual-NBD Engine  │ │
│  │ 32-bit ABI  │ Pion WebRTC  │ ALSA PCM  │ ATX Control  │ /dev/nbd0 & /dev/nbd1    │ │
│  └─────────────┴──────────────┴───────────┴──────────────┴──────────────────────────┘ │
└───────────────────────────────────────────┬───────────────────────────────────────────┘
                                            │ ioctl / configfs / ALSA / MTD-UBI
┌───────────────────────────────────────────▼───────────────────────────────────────────┐
│  Linux 6.1.84 (Rockchip RK3506G2 · ThunderBoot SPL · UBIFS on SPI-NAND or EXT4 on TF) │
│  ├─ USB Host (ff780000.usb)  <── MacroSilicon MS2109 (HDMI Video + Audio + 24C16 EDID)│
│  ├─ USB OTG  (ff740000.usb)  ──> Target PC (HID Keyboard + Mouse + LUN0 CD + LUN1 USB)│
│  ├─ FSPI     (ff488000.spi)  <── Winbond W25N01GVZEIG (128 MiB QSPI NAND)             │
│  ├─ SDMMC    (ff480000.mmc)  <── MicroSD / TF Card                                    │
│  └─ GPIO0_C0..C3 & GMAC0     <── ATX Optocouplers & 100M RMII Ethernet (YT8512C)      │
└───────────────────────────────────────────────────────────────────────────────────────┘
```

### RK3506G2 Hardware Pin Summary

| Subsystem | Interface / Controller | Details |
|---|---|---|
| **SoC & Memory** | Rockchip **RK3506G2** | 3× ARM Cortex-A7 @ 1.512 GHz (`armv7l`), 128 MB SiP DDR3 @ 750 MHz (4 MiB CMA) |
| **SPI NAND Flash** | `ff488000.spi` (`&fspi` CS0) | **Winbond `W25N01GVZEIG`** (1 Gbit / 128 MiB 3.3V QSPI NAND, 2 KB page, 128 KB block, `GPIO2_A0..A5`) |
| **TF / MicroSD** | `ff480000.mmc` (`mmc0`) | 3.3V 4-bit SDHC/SDXC (`max-frequency = 25 MHz`) |
| **HDMI Capture** | `ff780000.usb` (USB 2.0 Host) | On-board **MacroSilicon MS2109** (`534d:2109`) + external `24C16` I2C EEPROM |
| **Target Host USB** | `ff740000.usb` (USB 2.0 OTG) | Composite Gadget: `hid.keyboard`, `hid.mouse`, `mass_storage.usb0/lun.0` (CD-ROM) & `lun.1` (Removable Disk) |
| **Ethernet (`eth0`)** | `gmac0` (RMII, 50 MHz refclk out) | Motorcomm **YT8512C** PHY (MDIO address `0`) |
| **ATX Control** | `gpiochip0` (`GPIO0_C0..C3`) | Pin `16`: `HDD_LED` (in) · Pin `17`: `PWR_LED` (in) · Pin `18`: `RES_SW` (out) · Pin `19`: `PWR_SW` (out) |
| **Debug UART** | `ff0a0000.serial` (`UART0`) | **`115200 8N1`** (`ttyS0`) |

---

## Quick Start & Flashing Prebuilt Firmware

Download the prebuilt release images from [**GitHub Releases**](https://github.com/Oriuguisu/SlimKVM/releases). SlimKVM supports booting either from **on-board 128 MB SPI NAND** (no TF card required) or from a **TF / MicroSD card**.

### 1. MS2109 EEPROM Firmware (First-Time DIY Board Assembly Only)

If you assembled a bare PCB from OSHW, program [`SlimKVM-v1.0.0-MS2109-EEPROM-1080p60.bin`](firmware/MS2109_SlimKVM_1080p.bin) (`1,759 bytes`) starting at address `0x0000` into the MS2109's `AT24C16` I2C EEPROM. This enables native **`1920×1080 @ 60 Hz`** HDMI EDID (`SlimKVM` display identifier, `SlimKVM Vid` / `SlimKVM Aud` USB descriptors) and color/scaler patches.

### 2A. Booting from TF / MicroSD Card (Easiest)

1. Download **`SlimKVM-v1.0.0-RK3506G2-SDCard.img.xz`**.
2. Flash `.img.xz` directly onto any MicroSD card (`>= 512 MB`) using **[balenaEtcher](https://etcher.balena.io/)**, **[Rufus](https://rufus.ie/)**, **Raspberry Pi Imager**, or `dd`:
   ```bash
   xz -dc SlimKVM-v1.0.0-RK3506G2-SDCard.img.xz | sudo dd of=/dev/sdX bs=4M status=progress conv=fsync
   ```
3. Insert the TF card into the board, connect Ethernet + HDMI + USB OTG, and power on.

### 2B. Booting from On-Board SPI NAND (`Winbond W25N01GVZEIG`)

> **Important:** Always flash SPI NAND via **Rockchip USB MaskROM mode** (`update.img`) rather than writing raw `.img` files with an external IC clip/programmer, so Rockchip's `MiniLoaderAll.bin` properly formats the multi-copy `RKNS` IDB boot blocks, on-die ECC, and factory Bad Block Table (`BBT`).

1. Download **`SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img`**.
2. **Enter USB MaskROM mode**:
   - Remove any TF card from the board.
   - If the `W25N01GVZEIG` chip is blank, simply connect the board's **USB OTG port** to your PC—RK3506 automatically enters MaskROM mode (`VID_2207 PID_350F`). If SPI NAND already contains boot code, hold the `BOOT/MASKROM` button (or short FSPI `CLK` to `GND` briefly) while powering on.
3. Flash using **Rockchip RKDevTool** (Windows) or **`upgrade_tool`** (Linux/macOS):
   - **Windows (`RKDevTool`)**: Confirm the status bar says *"Found One MASKROM Device"*, open the **Upgrade Firmware (`升级固件`)** tab -> click **Firmware (`固件`)** -> select `SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img` -> click **Upgrade (`升级`)**.
   - **Linux (`upgrade_tool`)**:
     ```bash
     sudo upgrade_tool uf SlimKVM-v1.0.0-RK3506G2-SPINAND-W25N01GV-update.img
     ```
4. Once flashing finishes, the board automatically boots into Linux `6.1.84` (`ubi0:rootfs` UBIFS with >50 MB of free writable flash) in ~1 second.

### 3. Default Access & Credentials

- **Web Console**: **`http://slimkvm.local:8080`** *(or `http://<board-dhcp-ip>:8080`, or `http://slimkvm:8080` on Windows/local-DNS LANs)*
  - Username: `admin`
  - Password: `admin` *(Open the top-right **Account & Security** menu immediately after first login to change your username and password!)*
- **SSH (`Dropbear`, port `22`)**:
  - Username: `root`
  - Password: `rockchip` *(Note: Dropbear does not include `sftp-server`; use `scp -O` or `ssh` tar pipes for file transfers.)*

---

## Building from Source

### Prerequisites

- **Go** `1.23+`
- **Node.js** `20+` & `npm`
- *(Optional, for `slimkvm-h264`)*: `arm-linux-gnueabihf-gcc` with ARMv7 `libturbojpeg` and `libx264` headers/libraries
- *(Optional, for full OS image)*: Rockchip RK3506 Linux 6.1 Buildroot SDK (see [`bsp/rk3506/README.md`](bsp/rk3506/README.md))

### Build Commands

```bash
# 1. Local host build (Web UI + native Go binary -> bin/slimkvm)
make all

# 2. Cross-compile for RK3506G2 (32-bit ARMv7 -> bin/slimkvm-armv7)
make cross-build

# 3. Cross-compile ARMv7 NEON H.264 encoder helper (-> bin/slimkvm-h264)
make encoder CC=arm-linux-gnueabihf-gcc SYSROOT=/path/to/armhf/sysroot

# 4. Create standalone deployment tarball (-> dist/slimkvm-armv7.tar.gz)
make dist
```

### In-Place Upgrade on a Running Board

```bash
tar -xzf SlimKVM-v1.0.0-linux-armv7-app.tar.gz
tar -cf - -C slimkvm slimkvm slimkvm-h264 setup-gadget.sh web | \
  ssh root@<board-ip> "/etc/init.d/S95slimkvm stop; tar -xf - -C /opt/slimkvm && sync && /etc/init.d/S95slimkvm start"
```

---

## Repository Structure

```text
SlimKVM/
├── cmd/slimkvm/            # Main HTTP & WebSocket server entrypoint (Gin)
├── internal/
│   ├── api/                # Permission middlewares
│   ├── audio/              # ALSA UAC PCM capture & WebSocket broadcaster
│   ├── atx/                # Linux GPIO v2 character-device ATX power & LED controller
│   ├── auth/               # Atomic bcrypt user store, JWT auth, and sk_ API key store
│   ├── config/             # YAML configuration loader
│   ├── hid/                # Non-blocking USB HID keyboard & absolute/relative mouse writers
│   ├── mdns/               # Pure-Go mDNS (slimkvm.local), DNS-SD & LLMNR LAN discovery responder
│   ├── share/              # Temporary share-link store with granular permissions
│   ├── storage/            # Local ISO storage management
│   ├── video/              # 32/64-bit V4L2 capture, MJPEG hub, H.264 fMP4 muxer, Pion WebRTC
│   ├── vmedia/             # Pure-Go Linux NBD driver for Online CD-ROM (LUN0) & Shared USB Drive (LUN1)
│   └── ws/                 # Real-time HID input WebSocket handler
├── encoder/                # Parallel libjpeg-turbo + x264 ARMv7 NEON H.264 encoder (slimkvm-h264.c)
├── web/                    # React 18 + Ant Design 5 + TypeScript frontend (incl. virtualFat32.ts)
├── firmware/               # Custom MS2109 1080p60 EEPROM firmware & EDID/checksum Python tools
├── deploy/rk3506/          # Target board config.yaml, dual-LUN setup-gadget.sh, and init.d scripts
├── bsp/rk3506/             # Linux 6.1 DTS, kernel config fragments, Buildroot defconfig & partitions
└── scripts/                # Idempotent POSIX USB OTG Composite Gadget setup script
```

---

## API Overview

Authenticate via `Authorization: Bearer <jwt>` (or `?token=<jwt>` on WebSockets), `X-API-Key: sk_<id>.<secret>`, or share token `?share=<token>`.

| Category | Endpoints |
|---|---|
| **Auth & Account** | `POST /api/auth/login` · `GET /api/auth/user` · `POST /api/auth/password` · `POST /api/auth/username` · `GET/POST/DELETE /api/auth/users` · `GET/POST/DELETE /api/auth/apikeys` |
| **Share Links** | `GET/POST /api/share/links` · `DELETE /api/share/links/:id` · `GET /api/share/info` |
| **Video & WebRTC** | `GET/POST /api/video/params` · `GET /api/video/capabilities` · `WS /ws/video/mjpeg` · `WS /ws/video/h264` · `POST /api/webrtc/offer` · `POST /api/webrtc/candidate` |
| **Audio** | `GET /api/audio/status` · `WS /ws/audio` |
| **HID & Clipboard** | `GET/POST /api/hid/mode` · `POST /api/hid/text` · `WS /ws/hid` |
| **Virtual Media** | `WS /ws/vmedia` · `GET /api/vmedia/status` · `POST /api/vmedia/unmount` (Online ISO `LUN 0`)<br>`WS /ws/udisk` · `GET /api/udisk/status` · `POST /api/udisk/unmount` (2 GB Bidirectional Shared USB `LUN 1`) |
| **ATX Power** | `GET /api/atx/state` · `POST /api/atx/power` (`short` / `long`) · `POST /api/atx/reset` · `WS /ws/atx` |

---

## Security Notes

- SlimKVM listens on plain HTTP (`:8080`) by default to conserve RAM on the 128 MB SoC. Do **not** expose port `8080` directly to the public internet—place SlimKVM behind **Tailscale / WireGuard / ZeroTier** or a TLS-terminating reverse proxy (**Caddy / Nginx**).
- Change both the Web UI `admin` password and the SSH `root` password (`passwd` via SSH) immediately after flashing.
- Virtual Media (`LUN 0` & `LUN 1`) and USB HID grant physical-console access to the connected host; grant `vmedia`, `udisk`, `hid`, and `atx` permissions on Share Links only to trusted operators.

---

## License

This project is licensed under the **MIT + NO CLAUDE License (`MITNC-1.0`)** (`SPDX-License-Identifier: LicenseRef-MITNC-1.0`). See [LICENSE](LICENSE) for the full license text and exclusion terms.

- Official Website: **[https://slimkvm.net](https://slimkvm.net)**
