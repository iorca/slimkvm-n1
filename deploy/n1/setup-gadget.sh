#!/bin/sh
# SlimKVM USB Gadget setup script for Phicomm N1 (Amlogic S905D, DWC3 OTG)
# Configures USB OTG as HID keyboard (/dev/hidg0) + absolute mouse (/dev/hidg1) + Mass Storage
# UDC is auto-discovered from /sys/class/udc (meson-gxl exposes DWC3 controller)

set -e

GADGET_ROOT="/sys/kernel/config/usb_gadget"
GADGET_DIR="$GADGET_ROOT/slimkvm"

# Ensure configfs is mounted
if ! grep -q " /sys/kernel/config configfs " /proc/mounts 2>/dev/null; then
    mount -t configfs none /sys/kernel/config 2>/dev/null || true
fi

# Load required kernel modules (ignore if built-in)
modprobe configfs 2>/dev/null || true
modprobe libcomposite 2>/dev/null || true
modprobe usb_f_hid 2>/dev/null || true
modprobe usb_f_mass_storage 2>/dev/null || true

# Skip if already bound to UDC AND dual LUNs (lun.0 CD-ROM + lun.1 Shared USB Drive) are both ready
if [ -f "$GADGET_DIR/UDC" ] && [ -n "$(cat "$GADGET_DIR/UDC" 2>/dev/null)" ]; then
    if [ -d "$GADGET_DIR/functions/mass_storage.usb0/lun.1" ]; then
        echo "SlimKVM USB Gadget already bound to $(cat "$GADGET_DIR/UDC") (lun.0 + lun.1 ready)"
        exit 0
    fi
    echo "Upgrading SlimKVM USB Gadget to dual-LUN (adding lun.1 shared USB drive)..."
    echo "" > "$GADGET_DIR/UDC" 2>/dev/null || true
    rm -f "$GADGET_DIR/configs/c.1/mass_storage.usb0" 2>/dev/null || true
    mkdir -p "$GADGET_DIR/functions/mass_storage.usb0/lun.1"
    echo 1 > "$GADGET_DIR/functions/mass_storage.usb0/lun.1/removable"
    echo 0 > "$GADGET_DIR/functions/mass_storage.usb0/lun.1/cdrom"
    echo 0 > "$GADGET_DIR/functions/mass_storage.usb0/lun.1/ro"
    echo 0 > "$GADGET_DIR/functions/mass_storage.usb0/lun.1/nofua"
    echo "SlimKVM Shared USB      0100" > "$GADGET_DIR/functions/mass_storage.usb0/lun.1/inquiry_string" 2>/dev/null || true
    ln -s "$GADGET_DIR/functions/mass_storage.usb0" "$GADGET_DIR/configs/c.1/"
    UDC=$(ls /sys/class/udc 2>/dev/null | head -1)
    if [ -n "$UDC" ]; then
        echo "$UDC" > "$GADGET_DIR/UDC"
        echo "USB Gadget upgraded and rebound to $UDC"
        exit 0
    fi
fi

# Unbind any other gadget occupying the UDC (e.g. default Rockchip ADB gadget)
for g in "$GADGET_ROOT"/*; do
    [ -d "$g" ] || continue
    [ "$g" = "$GADGET_DIR" ] && continue
    if [ -f "$g/UDC" ] && [ -n "$(cat "$g/UDC" 2>/dev/null)" ]; then
        echo "" > "$g/UDC" 2>/dev/null || true
    fi
done

mkdir -p "$GADGET_DIR"
cd "$GADGET_DIR"

echo 0x1d6b > idVendor    # Linux Foundation
echo 0x0104 > idProduct   # Multifunction Composite Gadget
echo 0x0100 > bcdDevice
echo 0x0200 > bcdUSB

mkdir -p strings/0x409
echo "SlimKVM" > strings/0x409/manufacturer
echo "SlimKVM Composite Device" > strings/0x409/product
cat /proc/sys/kernel/random/boot_id > strings/0x409/serialnumber

mkdir -p configs/c.1/strings/0x409
echo "SlimKVM Config" > configs/c.1/strings/0x409/configuration
echo 250 > configs/c.1/MaxPower

# Unlink existing config symlinks if re-running after a partial unbind
rm -f configs/c.1/hid.keyboard configs/c.1/hid.mouse configs/c.1/mass_storage.usb0 2>/dev/null || true

# ===== HID Keyboard (/dev/hidg0) =====
if [ ! -d functions/hid.keyboard ]; then
    mkdir -p functions/hid.keyboard
    echo 1 > functions/hid.keyboard/protocol
    echo 1 > functions/hid.keyboard/subclass
    echo 8 > functions/hid.keyboard/report_length
    printf '\x05\x01\x09\x06\xa1\x01\x05\x07\x19\xe0\x29\xe7\x15\x00\x25\x01\x75\x01\x95\x08\x81\x02\x95\x01\x75\x08\x81\x01\x95\x05\x75\x01\x05\x08\x19\x01\x29\x05\x91\x02\x95\x01\x75\x03\x91\x01\x95\x06\x75\x08\x15\x00\x26\xff\x00\x05\x07\x19\x00\x29\xff\x81\x00\xc0' > functions/hid.keyboard/report_desc
fi

# ===== HID Mouse - Absolute Mode (/dev/hidg1) =====
if [ ! -d functions/hid.mouse ]; then
    mkdir -p functions/hid.mouse
    echo 0 > functions/hid.mouse/protocol
    echo 0 > functions/hid.mouse/subclass
    echo 6 > functions/hid.mouse/report_length
    printf '\x05\x01\x09\x02\xa1\x01\x09\x01\xa1\x00\x05\x09\x19\x01\x29\x05\x15\x00\x25\x01\x95\x05\x75\x01\x81\x02\x95\x01\x75\x03\x81\x01\x05\x01\x09\x30\x09\x31\x15\x00\x26\xff\x7f\x75\x10\x95\x02\x81\x02\x09\x38\x15\x81\x25\x7f\x75\x08\x95\x01\x81\x06\xc0\xc0' > functions/hid.mouse/report_desc
fi

# ===== USB Mass Storage =====
# lun.0: Virtual CD-ROM / ISO Online Mount
mkdir -p functions/mass_storage.usb0/lun.0
echo 1 > functions/mass_storage.usb0/lun.0/removable
echo 1 > functions/mass_storage.usb0/lun.0/cdrom
echo 0 > functions/mass_storage.usb0/lun.0/nofua

# lun.1: Bidirectional Read-Write Virtual Shared USB Flash Drive
mkdir -p functions/mass_storage.usb0/lun.1
echo 1 > functions/mass_storage.usb0/lun.1/removable
echo 0 > functions/mass_storage.usb0/lun.1/cdrom
echo 0 > functions/mass_storage.usb0/lun.1/ro
echo 0 > functions/mass_storage.usb0/lun.1/nofua
echo "SlimKVM Shared USB      0100" > functions/mass_storage.usb0/lun.1/inquiry_string 2>/dev/null || true

# Link functions to configuration
[ -L configs/c.1/hid.keyboard ] || ln -s functions/hid.keyboard configs/c.1/
[ -L configs/c.1/hid.mouse ] || ln -s functions/hid.mouse configs/c.1/
[ -L configs/c.1/mass_storage.usb0 ] || ln -s functions/mass_storage.usb0 configs/c.1/

# Wait for UDC and bind
UDC=""
i=0
while [ "$i" -lt 5 ]; do
    UDC=$(ls /sys/class/udc 2>/dev/null | head -1)
    [ -n "$UDC" ] && break
    sleep 1
    i=$((i + 1))
done

if [ -n "$UDC" ]; then
    echo "$UDC" > UDC
    echo "USB Gadget bound to $UDC"
else
    echo "ERROR: No UDC found"
    exit 1
fi

echo "SlimKVM USB Gadget ready: /dev/hidg0, /dev/hidg1, mass_storage.usb0"
