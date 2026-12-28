#!/usr/bin/env python3
"""Parse MacroSilicon MS2109 external I2C EEPROM (24C16) firmware (.bin):
decodes header, USB device names, checksums, and full 256-byte HDMI EDID (Base + CEA-861).

Usage:
    python parse_ms2109.py [firmware.bin]
Defaults to MS2109_SlimKVM_1080p.bin in the same directory.
"""
import os
import sys
import struct
import hashlib

HERE = os.path.dirname(os.path.abspath(__file__))
target = sys.argv[1] if len(sys.argv) > 1 else os.path.join(HERE, 'MS2109_SlimKVM_1080p.bin')
data = open(target, 'rb').read()

print(f'File        : {target}')
print(f'File size   : {len(data)} bytes (0x{len(data):04X})')
print(f'MD5         : {hashlib.md5(data).hexdigest()}')
print(f'Header[0:2] : {data[0:2].hex(" ")} (Magic A5 5A)')
pay_len = struct.unpack_from('>H', data, 2)[0]
payload = data[0x30:0x30 + pay_len]
print(f'Header[2:4] : 0x{pay_len:04X} ({pay_len} bytes) == len(data[0x30:0x{0x30+pay_len:04X}]) = {len(payload)}')
print(f'Header[4:6] : 0x{data[4]:02X}{data[5]:02X}')
print(f'Header[6:10]: {data[6:10].hex(" ")} (VID/PID override; FF FF FF FF = default 534D:2109)')
print(f'Header[10:12]: {data[10:12].hex(" ")} (feature flags)')
print(f'Header[12:16]: {data[12:16].hex(" ")} (BCD build date)')
print(f'Header[16:32]: len=0x{data[16]:02X} video_name={bytes(data[17:17+data[16]-1])!r}')
print(f'Header[32:48]: len=0x{data[32]:02X} audio_name={bytes(data[33:33+data[32]-1])!r}')

tail_off = 0x30 + pay_len
if tail_off + 4 <= len(data):
    hdr_chk, pay_chk = struct.unpack_from('>HH', data, tail_off)
    calc_hdr = sum(data[0x02:0x30]) & 0xFFFF
    calc_pay = sum(payload) & 0xFFFF
    print(f'Header Sum  : stored=0x{hdr_chk:04X} calculated=0x{calc_hdr:04X} ({"OK" if hdr_chk == calc_hdr else "MISMATCH"})')
    print(f'Payload Sum : stored=0x{pay_chk:04X} calculated=0x{calc_pay:04X} ({"OK" if pay_chk == calc_pay else "MISMATCH"})')

edid_off = data.find(b'\x00\xff\xff\xff\xff\xff\xff\x00')
if edid_off < 0:
    print('No EDID signature found.')
    sys.exit(0)

edid = data[edid_off:edid_off + 256]
print(f'\n================ EDID BLOCK 0 (0x{edid_off:04X}..0x{edid_off+0x7F:04X}) ================')
print(f'Block 0 checksum sum = 0x{sum(edid[:128]) & 0xFF:02X} (00 = VALID)')
mfg_raw = struct.unpack_from('>H', edid, 8)[0]
mfg = ''.join(chr(((mfg_raw >> s) & 0x1F) + 64) for s in (10, 5, 0))
prod = struct.unpack_from('<H', edid, 10)[0]
ser = struct.unpack_from('<I', edid, 12)[0]
week, year = edid[16], edid[17] + 1990
print(f'Manufacturer ID : {mfg} (0x{mfg_raw:04X}), Product=0x{prod:04X}, Serial={ser}, Date={year}-W{week}')
print(f'EDID Version    : {edid[18]}.{edid[19]}, Extensions: {edid[126]}')

def parse_dtd(b):
    pclk = struct.unpack_from('<H', b, 0)[0] * 10000
    hact = b[2] | ((b[4] & 0xF0) << 4)
    hblk = b[3] | ((b[4] & 0x0F) << 8)
    vact = b[5] | ((b[7] & 0xF0) << 4)
    vblk = b[6] | ((b[7] & 0x0F) << 8)
    interlaced = bool(b[17] & 0x80)
    htot, vtot = hact + hblk, vact + vblk
    fps = pclk / (htot * vtot) if htot and vtot else 0
    return f'{hact}x{vact}{"i" if interlaced else "p"}@{fps:.2f}Hz (pclk={pclk/1e6:.2f}MHz, total={htot}x{vtot})'

for i in range(4):
    d = edid[54 + 18 * i : 72 + 18 * i]
    if d[0] != 0 or d[1] != 0:
        print(f'  DTD {i}: {parse_dtd(d)}')
    elif d[3] == 0xFC:
        print(f'  Monitor Name: {d[5:].decode("ascii", errors="replace").strip()!r}')

if len(edid) >= 256:
    cea = edid[128:256]
    print(f'\n================ EDID BLOCK 1: CEA-861 (0x{edid_off+0x80:04X}..0x{edid_off+0xFF:04X}) ================')
    print(f'Block 1 checksum sum = 0x{sum(cea) & 0xFF:02X} (00 = VALID)')
    vic_table = {
        1:'640x480p@60', 2:'720x480p@60(4:3)', 3:'720x480p@60(16:9)', 4:'1280x720p@60',
        5:'1920x1080i@60', 6:'720(1440)x480i@60(4:3)', 7:'720(1440)x480i@60(16:9)',
        16:'1920x1080p@60', 17:'720x576p@50(4:3)', 18:'720x576p@50(16:9)', 19:'1280x720p@50',
        20:'1920x1080i@50', 21:'720(1440)x576i@50(4:3)', 22:'720(1440)x576i@50(16:9)',
        31:'1920x1080p@50', 32:'1920x1080p@24', 33:'1920x1080p@25', 34:'1920x1080p@30',
        94:'3840x2160p@25', 95:'3840x2160p@30', 96:'3840x2160p@50', 97:'3840x2160p@60',
        99:'4096x2160p@25', 100:'4096x2160p@30',
    }
    idx = 4
    dtd_off = cea[2]
    while idx < dtd_off:
        hdr = cea[idx]
        tag, ln = (hdr >> 5) & 7, hdr & 0x1F
        body = cea[idx + 1 : idx + 1 + ln]
        if tag == 2:
            vics = []
            for b in body:
                nat = '*' if (b & 0x80) and (b & 0x7F) <= 64 else ''
                v = (b & 0x7F) if (b & 0x7F) <= 64 and (b & 0x80) else b
                vics.append(f'VIC {v}{nat} ({vic_table.get(v, "?")})')
            print('  Video Data Block:', ', '.join(vics))
        elif tag == 1:
            for j in range(0, len(body), 3):
                b0, b1, b2 = body[j:j+3]
                ch = (b0 & 7) + 1
                rates = [r for bit, r in [(0,'32k'),(1,'44.1k'),(2,'48k'),(3,'88.2k'),(4,'96k'),(5,'176.4k'),(6,'192k')] if b1 & (1<<bit)]
                bits = [bt for bit, bt in [(0,'16bit'),(1,'20bit'),(2,'24bit')] if b2 & (1<<bit)]
                print(f'  Audio Data Block: LPCM ch={ch} rates={rates} depths={bits}')
        idx += 1 + ln
    p_dtd = dtd_off
    while p_dtd + 18 <= 127:
        d = cea[p_dtd:p_dtd + 18]
        if d[0] == 0 and d[1] == 0:
            break
        print('  CEA DTD:', parse_dtd(d))
        p_dtd += 18
