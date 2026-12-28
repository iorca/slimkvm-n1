# RK3506G2 Linux 6.1 & Buildroot BSP Configurations

This directory contains the device trees, Linux 6.1 kernel configuration fragments, Rockchip SDK board defconfigs, Buildroot defconfig, and flash partition tables for **SlimKVM** (`Rockchip RK3506G2` 3-core Cortex-A7 + `128 MB` SiP DDR3 + `MacroSilicon MS2109`).

## Files

| File | Purpose |
|---|---|
| `slimkvm-rk3506g.dts` | Board Device Tree for **TF / MicroSD Card** boot (`root=/dev/mmcblk0p6`, `ext4`) |
| `slimkvm-rk3506g-spinand.dts` | Board Device Tree for **Winbond `W25N01GVZEIG` (128 MiB QSPI NAND)** boot (`ubi.mtd=5 root=ubi0:rootfs`, `ubifs`) |
| `slimkvm-ext4.config` | Linux 6.1 kernel config fragment for TF / MicroSD target |
| `slimkvm-spinand.config` | Linux 6.1 kernel config fragment for SPI NAND (MTD + Rockchip SFC + UBI/UBIFS LZO/ZSTD + NBD + UVC/UAC + USB ConfigFS Gadget) |
| `slimkvm-rk3506g_defconfig` | Rockchip SDK board defconfig (TF / MicroSD) |
| `slimkvm-rk3506g-spinand_defconfig` | Rockchip SDK board defconfig (128 MiB QSPI NAND) |
| `rockchip_rk3506_slimkvm_defconfig` | Buildroot rootfs defconfig (`buildroot/configs/`) |
| `parameter-128M-sd.txt` | GPT partition layout for TF / MicroSD card |
| `parameter-128M-spinand.txt` | 128 KiB eraseblock-aligned partition layout for 128 MiB `W25N01GVZEIG` SPI NAND (`88 MiB` `rootfs` on `mtd5`) |

## Building with Rockchip RK3506 Buildroot SDK

Copy these files into your Rockchip `rk3506-buildroot-sdk` tree:

```bash
SDK=/path/to/rk3506-buildroot-sdk

cp slimkvm-rk3506g*.dts "$SDK/kernel-6.1/arch/arm/boot/dts/"
cp slimkvm-*.config "$SDK/kernel-6.1/arch/arm/configs/"
cp slimkvm-rk3506g*_defconfig parameter-128M-*.txt "$SDK/device/rockchip/.chips/rk3506/"
cp rockchip_rk3506_slimkvm_defconfig "$SDK/buildroot/configs/"
```

Then select either `slimkvm-rk3506g-spinand_defconfig` (for Winbond `W25N01GVZEIG` SPI NAND) or `slimkvm-rk3506g_defconfig` (for TF / MicroSD):

```bash
cd "$SDK"
./build.sh slimkvm-rk3506g-spinand_defconfig
./build.sh uboot
./build.sh kernel
./build.sh modules
./build.sh rootfs
./build.sh firmware
./build.sh updateimg
```

> **Note:** Strip debug symbols (`arm-none-linux-gnueabihf-strip --strip-debug`) from installed `.ko` modules before packing the rootfs to reduce `/lib/modules/6.1.84` from ~110 MB to ~7.8 MB.
