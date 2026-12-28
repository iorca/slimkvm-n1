#!/usr/bin/env python3
"""Customize MS2109 EEPROM firmware (from MS2109_Firmware_orig.bin -> MS2109_SlimKVM_1080p.bin):
- Sets USB Video/Audio names to 'SlimKVM Vid' / 'SlimKVM Aud' (11-char 0x0C slot format)
- Sets HDMI Monitor Name to 'SlimKVM'
- Sets Preferred DTD 0 and CEA-861 Native VIC to 1920x1080p@60.00Hz (VIC 16*)
- Preserves 720p@60 and 1280x768@60 in DTD 1 & DTD 2 and leaves 8051 patch code untouched
- Recalculates all 4 checksums (EDID Block 0, EDID Block 1, EEPROM Header 16-bit sum, EEPROM Payload 16-bit sum)
"""
import os
import struct
import hashlib

HERE = os.path.dirname(os.path.abspath(__file__))
src = os.path.join(HERE, 'MS2109_Firmware_orig.bin')
dst = os.path.join(HERE, 'MS2109_SlimKVM_1080p.bin')

orig = open(src, 'rb').read()
buf = bytearray(orig)

assert len(buf) == 1759 and buf[0:2] == b'\xA5\x5A'

# 1. USB Video & Audio device names (11 ASCII chars + 0x0C prefix + FF padding)
vid_name = b'SlimKVM Vid'
aud_name = b'SlimKVM Aud'
assert len(vid_name) == 11 and len(aud_name) == 11
buf[0x10:0x20] = bytes([0x0C]) + vid_name + b'\xFF\xFF\xFF\xFF'
buf[0x20:0x30] = bytes([0x0C]) + aud_name + b'\xFF\xFF\xFF\xFF'

# 2. EDID Block 0 (0x0180..0x01FF)
edid0 = bytearray(buf[0x180:0x200])
orig_dtd0_720p = bytes(edid0[54:72])
orig_dtd1_1280x768 = bytes(edid0[72:90])

# CEA-861 VIC 16: 1920x1080p@60.00Hz (148.50MHz, 2200x1125)
dtd_1080p60 = bytes([
    0x02, 0x3A, 0x80, 0x18, 0x71, 0x38, 0x2D, 0x40,
    0x58, 0x2C, 0x45, 0x00, 0x0F, 0x48, 0x42, 0x00, 0x00, 0x1E
])
edid0[54:72] = dtd_1080p60
edid0[72:90] = orig_dtd0_720p
edid0[90:108] = orig_dtd1_1280x768

mon_name = b'SlimKVM\x0A     '
assert len(mon_name) == 13
edid0[108:126] = bytes([0x00, 0x00, 0x00, 0xFC, 0x00]) + mon_name
edid0[127] = (-sum(edid0[:127])) & 0xFF
buf[0x180:0x200] = edid0

# 3. EDID Block 1: CEA-861 Extension (0x0200..0x027F)
cea = bytearray(buf[0x200:0x280])
cea[4:23] = bytes([0x52, 0x90, 0x1F, 0x04, 0x13, 0x02, 0x11, 0x03, 0x12, 0x06, 0x15, 0x07, 0x16, 0x05, 0x14, 0x5E, 0x5F, 0x63, 0x64])
cea[127] = (-sum(cea[:127])) & 0xFF
buf[0x200:0x280] = cea

# 4. EEPROM 16-bit checksums (0x06DB..0x06DE)
hdr_sum = sum(buf[0x0002:0x0030]) & 0xFFFF
pay_sum = sum(buf[0x0030:0x06DB]) & 0xFFFF
struct.pack_into('>HH', buf, 0x06DB, hdr_sum, pay_sum)

with open(dst, 'wb') as f:
    f.write(buf)

print(f'Generated {dst} ({len(buf)} bytes, MD5={hashlib.md5(buf).hexdigest()})')
print(f'HeaderSum=0x{hdr_sum:04X}, PayloadSum=0x{pay_sum:04X}, EDID0=0x{edid0[127]:02X}, EDID1=0x{cea[127]:02X}')
