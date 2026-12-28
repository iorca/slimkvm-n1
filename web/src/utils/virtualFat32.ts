/**
 * 浏览器端稀疏可读写 FAT32 虚拟 U 盘引擎 (MBR + FAT32 + VFAT UTF-16LE 长文件名)
 *
 * 设计亮点：
 * 1. KVM 板端 0 闪存占用、0 内存占用：所有块读写经 WebSocket 二进制帧由浏览器实时响应。
 * 2. 前端投入的大文件零拷贝：直接将簇区间映射到浏览器本地 File.slice()，不把 GB 级文件读入内存。
 * 3. 被控端写入稀疏存储 + Copy-on-Write：仅被控端实际写入的 8KB 数据簇分配内存，2 GiB 虚拟容量初始仅占 ~3 MB 元数据表。
 * 4. 实时双向目录解析：支持中文/日文/空格长文件名 (VFAT LFN)，自动过滤 Windows 系统隐藏目录 (System Volume Information / $RECYCLE.BIN)。
 */

const SECTOR_SIZE = 512
const SEC_PER_CLUS = 16 // 8 KiB / cluster -> 2 GiB 分区共 ~261,758 个簇 (>65525，严格符合 Microsoft FAT32 规范)
const CLUSTER_SIZE = SECTOR_SIZE * SEC_PER_CLUS // 8192
const PART_START_LBA = 2048
const RSVD_SECTORS = 32
const NUM_FATS = 2
const FAT_SECTORS = 2048 // 每个 FAT 表 1 MiB (可索引 262,144 个簇)
const DATA_START_LBA = PART_START_LBA + RSVD_SECTORS + NUM_FATS * FAT_SECTORS // LBA 6176 (~3.01 MiB)
const META_BYTE_LEN = DATA_START_LBA * SECTOR_SIZE

const FAT1_BYTE_OFFSET = (PART_START_LBA + RSVD_SECTORS) * SECTOR_SIZE
const FAT2_BYTE_OFFSET = (PART_START_LBA + RSVD_SECTORS + FAT_SECTORS) * SECTOR_SIZE
const FAT_EOF = 0x0fffffff
const FAT_MASK = 0x0fffffff

export const DEFAULT_UDISK_SIZE = 2 * 1024 * 1024 * 1024 // 2 GiB

interface HostFileExtent {
  id: string
  startCluster: number
  endCluster: number // inclusive
  file: File
}

export interface SharedFileEntry {
  id: string
  name: string
  path: string
  size: number
  firstCluster: number
  dirCluster: number
  slotStart: number // 包含 LFN 起始槽位
  slotEnd: number   // 8.3 短目录项槽位 (inclusive)
  modifiedMs: number
  fromRemote: boolean
}

const IGNORED_SYSTEM_NAMES = new Set([
  'system volume information',
  '$recycle.bin',
  '.spotlight-v100',
  '.trashes',
  '.fseventsd',
])

function encodeAscii(str: string, len: number): Uint8Array {
  const out = new Uint8Array(len)
  out.fill(0x20)
  for (let i = 0; i < Math.min(str.length, len); i++) {
    const code = str.charCodeAt(i)
    out[i] = code >= 0x20 && code < 0x7f ? code : 0x5f
  }
  return out
}

function toDosDateTime(ms: number): { date: number; time: number } {
  const d = new Date(ms > 946684800000 ? ms : Date.now())
  const year = Math.min(2107, Math.max(1980, d.getFullYear()))
  const month = d.getMonth() + 1
  const day = d.getDate()
  const hours = d.getHours()
  const mins = d.getMinutes()
  const secs = d.getSeconds()
  return {
    date: ((year - 1980) << 9) | (month << 5) | day,
    time: (hours << 11) | (mins << 5) | (secs >> 1),
  }
}

function fromDosDateTime(date: number, time: number): number {
  const year = ((date >> 9) & 0x7f) + 1980
  const month = Math.max(1, (date >> 5) & 0x0f) - 1
  const day = Math.max(1, date & 0x1f)
  const hours = (time >> 11) & 0x1f
  const mins = (time >> 5) & 0x3f
  const secs = (time & 0x1f) * 2
  return new Date(year, month, day, hours, mins, secs).getTime()
}

function lfnChecksum(short11: Uint8Array): number {
  let sum = 0
  for (let i = 0; i < 11; i++) {
    sum = (((sum & 1) << 7) + (sum >>> 1) + short11[i]) & 0xff
  }
  return sum
}

function isSimple83Upper(name: string): { ok: boolean; short11: Uint8Array } {
  const short11 = new Uint8Array(11)
  short11.fill(0x20)
  const dot = name.indexOf('.')
  if (name.indexOf('.', dot + 1) !== -1) return { ok: false, short11 }
  const base = dot >= 0 ? name.slice(0, dot) : name
  const ext = dot >= 0 ? name.slice(dot + 1) : ''
  if (base.length === 0 || base.length > 8 || ext.length > 3) return { ok: false, short11 }
  const validRe = /^[A-Z0-9$%'\-_@~`!(){}^#&]+$/
  if (!validRe.test(base) || (ext.length > 0 && !validRe.test(ext))) {
    return { ok: false, short11 }
  }
  for (let i = 0; i < base.length; i++) short11[i] = base.charCodeAt(i)
  for (let i = 0; i < ext.length; i++) short11[8 + i] = ext.charCodeAt(i)
  return { ok: true, short11 }
}

function makeShort83(name: string, usedShort: Set<string>): { short11: Uint8Array; needsLFN: boolean } {
  const simple = isSimple83Upper(name)
  const key0 = String.fromCharCode(...simple.short11)
  if (simple.ok && !usedShort.has(key0)) {
    usedShort.add(key0)
    return { short11: simple.short11, needsLFN: false }
  }

  const trimmed = name.replace(/^[.\s]+|[.\s]+$/g, '') || 'FILE'
  const lastDot = trimmed.lastIndexOf('.')
  const rawBase = lastDot > 0 ? trimmed.slice(0, lastDot) : trimmed
  const rawExt = lastDot > 0 ? trimmed.slice(lastDot + 1) : ''

  const sanitize = (s: string) => {
    let out = ''
    for (let i = 0; i < s.length; i++) {
      const c = s.charCodeAt(i)
      if (c <= 0x20 || c === 0x2e) continue
      if (c < 0x7f) {
        const ch = String.fromCharCode(c).toUpperCase()
        if (/^[A-Z0-9$%'\-_@~`!(){}^#&]$/.test(ch)) {
          out += ch
        } else {
          out += '_'
        }
      } else {
        out += '_'
      }
    }
    return out
  }

  const cleanBase = sanitize(rawBase) || 'FILE'
  const cleanExt = sanitize(rawExt).slice(0, 3)

  for (let idx = 1; idx < 100000; idx++) {
    const tail = `~${idx}`
    const prefixLen = Math.max(1, 8 - tail.length)
    const candBase = (cleanBase.slice(0, prefixLen) + tail).padEnd(8, ' ')
    const candExt = cleanExt.padEnd(3, ' ')
    const full = candBase + candExt
    if (!usedShort.has(full)) {
      usedShort.add(full)
      const short11 = new Uint8Array(11)
      for (let i = 0; i < 11; i++) short11[i] = full.charCodeAt(i)
      return { short11, needsLFN: true }
    }
  }

  const fallback = encodeAscii('FILE~999BIN', 11)
  return { short11: fallback, needsLFN: true }
}

function buildDirectoryEntries(
  fileName: string,
  fileSize: number,
  firstCluster: number,
  modifiedMs: number,
  usedShort: Set<string>,
): Uint8Array[] {
  const { short11, needsLFN } = makeShort83(fileName, usedShort)
  const entries: Uint8Array[] = []

  if (needsLFN) {
    const chk = lfnChecksum(short11)
    const codeUnits: number[] = []
    for (let i = 0; i < fileName.length; i++) {
      codeUnits.push(fileName.charCodeAt(i))
    }
    const numLfn = Math.max(1, Math.ceil(codeUnits.length / 13))
    for (let seq = numLfn; seq >= 1; seq--) {
      const ent = new Uint8Array(32)
      const dv = new DataView(ent.buffer)
      ent[0] = seq === numLfn ? (seq | 0x40) : seq
      ent[11] = 0x0f // ATTR_LONG_NAME
      ent[12] = 0x00
      ent[13] = chk
      dv.setUint16(26, 0, true)

      const baseIdx = (seq - 1) * 13
      const offsets = [1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30]
      for (let k = 0; k < 13; k++) {
        const pos = baseIdx + k
        let val = 0xffff
        if (pos < codeUnits.length) {
          val = codeUnits[pos]
        } else if (pos === codeUnits.length) {
          val = 0x0000
        }
        dv.setUint16(offsets[k], val, true)
      }
      entries.push(ent)
    }
  }

  const sEnt = new Uint8Array(32)
  const sDv = new DataView(sEnt.buffer)
  sEnt.set(short11, 0)
  sEnt[11] = 0x20 // ATTR_ARCHIVE
  sEnt[12] = 0x00
  sEnt[13] = 0x00
  const { date, time } = toDosDateTime(modifiedMs)
  sDv.setUint16(14, time, true)
  sDv.setUint16(16, date, true)
  sDv.setUint16(18, date, true)
  const clus = fileSize > 0 ? firstCluster : 0
  sDv.setUint16(20, (clus >>> 16) & 0xffff, true)
  sDv.setUint16(22, time, true)
  sDv.setUint16(24, date, true)
  sDv.setUint16(26, clus & 0xffff, true)
  sDv.setUint32(28, fileSize >>> 0, true)
  entries.push(sEnt)

  return entries
}

export class VirtualFat32Disk {
  readonly totalBytes: number
  readonly totalSectors: number
  readonly partSectors: number
  readonly totalClusters: number
  readonly label: string

  private metaBuf: Uint8Array
  private metaDv: DataView
  private writtenClusters = new Map<number, Uint8Array>()
  private hostExtents: HostFileExtent[] = []
  private frontendNames = new Set<string>()
  private volId: number
  private allocHint = 3
  private nextExtentId = 1

  constructor(sizeBytes = DEFAULT_UDISK_SIZE, label = 'SLIMKVM') {
    const alignedSectors = Math.floor(sizeBytes / SECTOR_SIZE)
    this.totalSectors = alignedSectors
    this.totalBytes = alignedSectors * SECTOR_SIZE
    this.partSectors = alignedSectors - PART_START_LBA
    const dataSectors = this.partSectors - (RSVD_SECTORS + NUM_FATS * FAT_SECTORS)
    this.totalClusters = Math.min(Math.floor(dataSectors / SEC_PER_CLUS), (FAT_SECTORS * SECTOR_SIZE) / 4 - 4)
    this.label = label.toUpperCase().slice(0, 11)
    this.volId = (Math.floor(Math.random() * 0xffffffff) >>> 0) || 0x20261222
    this.metaBuf = new Uint8Array(META_BYTE_LEN)
    this.metaDv = new DataView(this.metaBuf.buffer)
    this.formatEmpty()
  }

  private formatEmpty() {
    this.metaBuf.fill(0)
    this.writtenClusters.clear()
    this.hostExtents = []
    this.frontendNames.clear()
    this.allocHint = 3

    // 1. MBR (LBA 0)
    this.metaDv.setUint32(440, (this.volId ^ 0x534b564d) >>> 0, true)
    const p1 = 446
    this.metaBuf[p1 + 0] = 0x00
    this.metaBuf[p1 + 1] = 0x20
    this.metaBuf[p1 + 2] = 0x21
    this.metaBuf[p1 + 3] = 0x00
    this.metaBuf[p1 + 4] = 0x0c // FAT32 LBA
    this.metaBuf[p1 + 5] = 0xfe
    this.metaBuf[p1 + 6] = 0xff
    this.metaBuf[p1 + 7] = 0xff
    this.metaDv.setUint32(p1 + 8, PART_START_LBA, true)
    this.metaDv.setUint32(p1 + 12, this.partSectors, true)
    this.metaBuf[510] = 0x55
    this.metaBuf[511] = 0xaa

    // 2. FAT32 VBR (LBA 2048 & Backup LBA 2054)
    this.writeBootSector(PART_START_LBA)
    this.writeBootSector(PART_START_LBA + 6)

    // 3. FAT1 & FAT2 初始化
    this.setFatEntry(0, 0x0ffffff8)
    this.setFatEntry(1, 0x0fffffff)
    this.setFatEntry(2, FAT_EOF) // Cluster 2 = Root Directory

    // 4. Root Directory Cluster 2 (写入卷标项)
    const rootBuf = new Uint8Array(CLUSTER_SIZE)
    rootBuf.set(encodeAscii(this.label, 11), 0)
    rootBuf[11] = 0x08 // ATTR_VOLUME_ID
    const { date, time } = toDosDateTime(Date.now())
    const rdv = new DataView(rootBuf.buffer)
    rdv.setUint16(22, time, true)
    rdv.setUint16(24, date, true)
    this.writtenClusters.set(2, rootBuf)

    // 5. FSInfo (LBA 2049 & Backup LBA 2055)
    this.updateFSInfo()
  }

  private writeBootSector(lba: number) {
    const off = lba * SECTOR_SIZE
    const b = this.metaBuf
    const dv = this.metaDv
    b[off + 0] = 0xeb
    b[off + 1] = 0x58
    b[off + 2] = 0x90
    b.set(encodeAscii('MSWIN4.1', 8), off + 3)
    dv.setUint16(off + 11, SECTOR_SIZE, true)
    b[off + 13] = SEC_PER_CLUS
    dv.setUint16(off + 14, RSVD_SECTORS, true)
    b[off + 16] = NUM_FATS
    dv.setUint16(off + 17, 0, true)
    dv.setUint16(off + 19, 0, true)
    b[off + 21] = 0xf8
    dv.setUint16(off + 22, 0, true)
    dv.setUint16(off + 24, 63, true)
    dv.setUint16(off + 26, 255, true)
    dv.setUint32(off + 28, PART_START_LBA, true)
    dv.setUint32(off + 32, this.partSectors, true)
    dv.setUint32(off + 36, FAT_SECTORS, true)
    dv.setUint16(off + 40, 0, true)
    dv.setUint16(off + 42, 0, true)
    dv.setUint32(off + 44, 2, true) // RootClus = 2
    dv.setUint16(off + 48, 1, true) // FSInfo = 1
    dv.setUint16(off + 50, 6, true) // BkBootSec = 6
    b[off + 64] = 0x80
    b[off + 66] = 0x29
    dv.setUint32(off + 67, this.volId, true)
    b.set(encodeAscii(this.label, 11), off + 71)
    b.set(encodeAscii('FAT32   ', 8), off + 82)
    b[off + 510] = 0x55
    b[off + 511] = 0xaa
  }

  // 旋转卷序列号：前端增删文件并触发 USB 介质重插时强制被控端系统丢弃旧目录缓存
  rotateVolumeId() {
    this.volId = ((this.volId + 0x01030507) >>> 0) || 0x20261223
    this.writeBootSector(PART_START_LBA)
    this.writeBootSector(PART_START_LBA + 6)
    this.updateFSInfo()
  }

  private getFatEntry(cluster: number): number {
    if (cluster < 0 || cluster >= this.totalClusters + 2) return FAT_EOF
    return this.metaDv.getUint32(FAT1_BYTE_OFFSET + cluster * 4, true) & FAT_MASK
  }

  private setFatEntry(cluster: number, val: number) {
    if (cluster < 0 || cluster >= this.totalClusters + 2) return
    const v = (val & FAT_MASK) >>> 0
    this.metaDv.setUint32(FAT1_BYTE_OFFSET + cluster * 4, v, true)
    this.metaDv.setUint32(FAT2_BYTE_OFFSET + cluster * 4, v, true)
  }

  private writeFSInfoAt(lba: number, freeCount: number, nextFree: number) {
    const off = lba * SECTOR_SIZE
    this.metaBuf.fill(0, off, off + SECTOR_SIZE)
    this.metaDv.setUint32(off + 0, 0x41615252, true)
    this.metaDv.setUint32(off + 484, 0x61417272, true)
    this.metaDv.setUint32(off + 488, freeCount >>> 0, true)
    this.metaDv.setUint32(off + 492, nextFree >>> 0, true)
    this.metaDv.setUint32(off + 508, 0xaa550000, true)
  }

  private updateFSInfo() {
    const maxClus = this.totalClusters + 1
    let freeCount = 0
    let firstFree = 3
    let foundFirst = false
    for (let c = 2; c <= maxClus; c++) {
      if (this.getFatEntry(c) === 0) {
        freeCount++
        if (!foundFirst && c >= 3) {
          firstFree = c
          foundFirst = true
        }
      }
    }
    this.writeFSInfoAt(PART_START_LBA + 1, freeCount, firstFree)
    this.writeFSInfoAt(PART_START_LBA + 7, freeCount, firstFree)
  }

  private findContiguousFreeClusters(count: number): number {
    if (count <= 0) return 0
    const maxClus = this.totalClusters + 1
    const searchFrom = (start: number, limit: number): number => {
      let runStart = start
      let runLen = 0
      for (let c = start; c <= limit; c++) {
        if (this.getFatEntry(c) === 0 && !this.writtenClusters.has(c)) {
          if (runLen === 0) runStart = c
          runLen++
          if (runLen === count) return runStart
        } else {
          runLen = 0
        }
      }
      return -1
    }

    let found = searchFrom(Math.max(3, this.allocHint), maxClus)
    if (found < 0 && this.allocHint > 3) {
      found = searchFrom(3, Math.min(maxClus, this.allocHint + count))
    }
    return found
  }

  private findHostExtent(cluster: number): HostFileExtent | null {
    let lo = 0
    let hi = this.hostExtents.length - 1
    while (lo <= hi) {
      const mid = (lo + hi) >>> 1
      const ext = this.hostExtents[mid]
      if (cluster < ext.startCluster) {
        hi = mid - 1
      } else if (cluster > ext.endCluster) {
        lo = mid + 1
      } else {
        return ext
      }
    }
    return null
  }

  private insertHostExtent(ext: HostFileExtent) {
    this.hostExtents.push(ext)
    this.hostExtents.sort((a, b) => a.startCluster - b.startCluster)
  }

  private async readClusterBytes(cluster: number): Promise<Uint8Array> {
    const written = this.writtenClusters.get(cluster)
    if (written) return written

    const ext = this.findHostExtent(cluster)
    if (ext) {
      const fileOffset = (cluster - ext.startCluster) * CLUSTER_SIZE
      const endOffset = Math.min(ext.file.size, fileOffset + CLUSTER_SIZE)
      const out = new Uint8Array(CLUSTER_SIZE)
      if (endOffset > fileOffset) {
        const ab = await ext.file.slice(fileOffset, endOffset).arrayBuffer()
        out.set(new Uint8Array(ab), 0)
      }
      return out
    }
    return new Uint8Array(CLUSTER_SIZE)
  }

  // 响应内核 NBD_CMD_READ（任意字节偏移与长度）
  async readRange(offset: number, length: number): Promise<Uint8Array> {
    const out = new Uint8Array(length)
    if (length <= 0 || offset >= this.totalBytes) return out

    let curOff = offset
    let dstOff = 0
    let rem = Math.min(length, this.totalBytes - offset)

    if (curOff < META_BYTE_LEN) {
      const n = Math.min(rem, META_BYTE_LEN - curOff)
      out.set(this.metaBuf.subarray(curOff, curOff + n), dstOff)
      curOff += n
      dstOff += n
      rem -= n
    }

    while (rem > 0) {
      const dataRel = curOff - META_BYTE_LEN
      const clusterIdx = 2 + Math.floor(dataRel / CLUSTER_SIZE)
      const inClusterOff = dataRel % CLUSTER_SIZE
      const chunkLen = Math.min(rem, CLUSTER_SIZE - inClusterOff)

      if (clusterIdx >= 2 && clusterIdx <= this.totalClusters + 1) {
        const written = this.writtenClusters.get(clusterIdx)
        if (written) {
          out.set(written.subarray(inClusterOff, inClusterOff + chunkLen), dstOff)
        } else {
          const ext = this.findHostExtent(clusterIdx)
          if (ext) {
            const fileOff = (clusterIdx - ext.startCluster) * CLUSTER_SIZE + inClusterOff
            const avail = Math.min(chunkLen, Math.max(0, ext.file.size - fileOff))
            if (avail > 0) {
              const ab = await ext.file.slice(fileOff, fileOff + avail).arrayBuffer()
              out.set(new Uint8Array(ab), dstOff)
            }
          }
        }
      }

      curOff += chunkLen
      dstOff += chunkLen
      rem -= chunkLen
    }

    return out
  }

  // 响应内核 NBD_CMD_WRITE（支持被控端任意新建/修改/删除文件，对前端映射文件自动执行 Copy-on-Write）
  async writeRange(offset: number, data: Uint8Array): Promise<void> {
    if (data.byteLength === 0 || offset >= this.totalBytes) return

    let curOff = offset
    let srcOff = 0
    let rem = Math.min(data.byteLength, this.totalBytes - offset)

    if (curOff < META_BYTE_LEN) {
      const n = Math.min(rem, META_BYTE_LEN - curOff)
      this.metaBuf.set(data.subarray(srcOff, srcOff + n), curOff)
      curOff += n
      srcOff += n
      rem -= n
    }

    while (rem > 0) {
      const dataRel = curOff - META_BYTE_LEN
      const clusterIdx = 2 + Math.floor(dataRel / CLUSTER_SIZE)
      const inClusterOff = dataRel % CLUSTER_SIZE
      const chunkLen = Math.min(rem, CLUSTER_SIZE - inClusterOff)

      if (clusterIdx >= 2 && clusterIdx <= this.totalClusters + 1) {
        let cBuf = this.writtenClusters.get(clusterIdx)
        if (!cBuf) {
          if (chunkLen < CLUSTER_SIZE && this.findHostExtent(clusterIdx)) {
            cBuf = await this.readClusterBytes(clusterIdx)
          } else {
            cBuf = new Uint8Array(CLUSTER_SIZE)
          }
          this.writtenClusters.set(clusterIdx, cBuf)
        }
        cBuf.set(data.subarray(srcOff, srcOff + chunkLen), inClusterOff)
      }

      curOff += chunkLen
      srcOff += chunkLen
      rem -= chunkLen
    }
  }

  private getClusterChain(startCluster: number, maxClusters = 262144): number[] {
    const chain: number[] = []
    if (startCluster < 2 || startCluster > this.totalClusters + 1) return chain
    const seen = new Set<number>()
    let cur = startCluster
    while (cur >= 2 && cur <= this.totalClusters + 1 && !seen.has(cur) && chain.length < maxClusters) {
      seen.add(cur)
      chain.push(cur)
      const next = this.getFatEntry(cur)
      if (next >= 0x0ffffff8 || next < 2) break
      cur = next
    }
    return chain
  }

  // 前端向共享 U 盘添加本地文件（零拷贝映射，保留被控端已写入的所有现有文件）
  addFrontendFiles(files: File[]): { added: number; skippedReason?: string } {
    let added = 0
    const existing = this.listFiles()
    const rootExistingNames = new Map<string, SharedFileEntry>()
    for (const item of existing) {
      if (!item.path.includes('/')) {
        rootExistingNames.set(item.name.toLowerCase(), item)
      }
    }

    // 收集根目录当前已占用的 8.3 短文件名，避免冲突
    const usedShort = new Set<string>()
    const rootChain = this.getClusterChain(2)
    for (const clus of rootChain) {
      const buf = this.writtenClusters.get(clus)
      if (!buf) continue
      for (let off = 0; off + 32 <= CLUSTER_SIZE; off += 32) {
        const b0 = buf[off]
        if (b0 === 0x00) break
        if (b0 === 0xe5 || buf[off + 11] === 0x0f || (buf[off + 11] & 0x08) !== 0) continue
        usedShort.add(String.fromCharCode(...buf.subarray(off, off + 11)))
      }
    }

    for (const file of files) {
      if (file.size > 0xffffffff) {
        return { added, skippedReason: `${file.name}: FAT32 单文件上限为 4 GB` }
      }
      // 若根目录存在同名文件，先原地移除旧同名项
      const prev = rootExistingNames.get(file.name.toLowerCase())
      if (prev) {
        this.deleteFile(prev)
        rootExistingNames.delete(file.name.toLowerCase())
      }

      const numClusters = file.size > 0 ? Math.ceil(file.size / CLUSTER_SIZE) : 0
      let startCluster = 0
      if (numClusters > 0) {
        startCluster = this.findContiguousFreeClusters(numClusters)
        if (startCluster < 2) {
          return { added, skippedReason: `${file.name}: 虚拟 U 盘剩余连续空间不足` }
        }
        for (let i = 0; i < numClusters; i++) {
          const c = startCluster + i
          this.setFatEntry(c, i === numClusters - 1 ? FAT_EOF : c + 1)
        }
        this.allocHint = startCluster + numClusters
        this.insertHostExtent({
          id: `ext-${this.nextExtentId++}`,
          startCluster,
          endCluster: startCluster + numClusters - 1,
          file,
        })
      }

      const dirEntries = buildDirectoryEntries(
        file.name,
        file.size,
        startCluster,
        file.lastModified || Date.now(),
        usedShort,
      )
      this.appendRootDirEntries(dirEntries)
      this.frontendNames.add(file.name.toLowerCase())
      added++
    }

    if (added > 0) {
      this.rotateVolumeId()
    }
    return { added }
  }

  private appendRootDirEntries(entries: Uint8Array[]) {
    const neededSlots = entries.length
    const slotsPerCluster = CLUSTER_SIZE / 32 // 256
    let chain = this.getClusterChain(2)
    if (chain.length === 0) {
      this.setFatEntry(2, FAT_EOF)
      this.writtenClusters.set(2, new Uint8Array(CLUSTER_SIZE))
      chain = [2]
    }

    const ensureClusterBuf = (c: number): Uint8Array => {
      let b = this.writtenClusters.get(c)
      if (!b) {
        b = new Uint8Array(CLUSTER_SIZE)
        this.writtenClusters.set(c, b)
      }
      return b
    }

    // 在根目录簇链中寻找连续 neededSlots 个空闲目录项（0x00 表示此后直到链尾均空闲，0xE5 表示单槽已删除）
    const totalSlots = chain.length * slotsPerCluster
    let runStart = -1
    let runLen = 0
    let seenZeroEnd = false
    for (let gSlot = 0; gSlot < totalSlots; gSlot++) {
      const c = chain[Math.floor(gSlot / slotsPerCluster)]
      const off = (gSlot % slotsPerCluster) * 32
      const b = ensureClusterBuf(c)
      const firstByte = b[off]
      if (firstByte === 0x00) {
        seenZeroEnd = true
      }
      if (seenZeroEnd || firstByte === 0xe5) {
        if (runLen === 0) runStart = gSlot
        runLen++
        if (runLen === neededSlots) {
          this.writeDirSlots(chain, runStart, entries, seenZeroEnd)
          return
        }
      } else {
        runLen = 0
      }
    }

    // 当前根目录簇空间不足，自动扩容新目录簇并串联到 FAT
    const newClus = this.findContiguousFreeClusters(1)
    if (newClus < 2) {
      throw new Error('Root directory cluster allocation failed')
    }
    const lastClus = chain[chain.length - 1]
    this.setFatEntry(lastClus, newClus)
    this.setFatEntry(newClus, FAT_EOF)
    this.writtenClusters.set(newClus, new Uint8Array(CLUSTER_SIZE))
    const startSlot = runLen > 0 ? runStart : chain.length * slotsPerCluster
    chain.push(newClus)
    this.writeDirSlots(chain, startSlot, entries, true)
  }

  private writeDirSlots(chain: number[], startGlobalSlot: number, entries: Uint8Array[], markEndZero: boolean) {
    const slotsPerCluster = CLUSTER_SIZE / 32
    for (let i = 0; i < entries.length; i++) {
      const g = startGlobalSlot + i
      const c = chain[Math.floor(g / slotsPerCluster)]
      const off = (g % slotsPerCluster) * 32
      let b = this.writtenClusters.get(c)
      if (!b) {
        b = new Uint8Array(CLUSTER_SIZE)
        this.writtenClusters.set(c, b)
      }
      b.set(entries[i], off)
    }
    if (markEndZero) {
      const endG = startGlobalSlot + entries.length
      if (endG < chain.length * slotsPerCluster) {
        const c = chain[Math.floor(endG / slotsPerCluster)]
        const off = (endG % slotsPerCluster) * 32
        const b = this.writtenClusters.get(c)
        if (b && b[off] !== 0x00) {
          b[off] = 0x00
        }
      }
    }
  }

  // 删除虚拟 U 盘中的指定文件并释放 FAT 簇链与内存块
  deleteFile(entry: SharedFileEntry): void {
    const dirChain = this.getClusterChain(entry.dirCluster)
    const slotsPerCluster = CLUSTER_SIZE / 32
    for (let s = entry.slotStart; s <= entry.slotEnd; s++) {
      const cIdx = Math.floor(s / slotsPerCluster)
      if (cIdx < 0 || cIdx >= dirChain.length) continue
      const c = dirChain[cIdx]
      const off = (s % slotsPerCluster) * 32
      const b = this.writtenClusters.get(c)
      if (b) {
        b[off] = 0xe5
      }
    }
    if (!entry.path.includes('/')) {
      this.frontendNames.delete(entry.name.toLowerCase())
    }

    if (entry.firstCluster >= 2) {
      const fileChain = this.getClusterChain(entry.firstCluster)
      const freedSet = new Set(fileChain)
      for (const c of fileChain) {
        this.setFatEntry(c, 0)
        this.writtenClusters.delete(c)
      }
      this.hostExtents = this.hostExtents.filter(
        (ext) => !(freedSet.has(ext.startCluster) && freedSet.has(ext.endCluster)),
      )
    }

    this.rotateVolumeId()
  }

  // 实时解析 FAT32 目录树（同时涵盖前端投入的文件与被控端在任意子目录下写入的文件）
  listFiles(): SharedFileEntry[] {
    const results: SharedFileEntry[] = []
    const visitedDirs = new Set<number>()

    const walkDir = (dirStartCluster: number, prefix: string, depth: number) => {
      if (depth > 8 || visitedDirs.has(dirStartCluster)) return
      visitedDirs.add(dirStartCluster)

      const chain = this.getClusterChain(dirStartCluster, 4096)
      if (chain.length === 0) return

      const slotsPerCluster = CLUSTER_SIZE / 32
      let lfnParts: { seq: number; text: string; chk: number }[] = []
      let lfnStartSlot = -1

      for (let ci = 0; ci < chain.length; ci++) {
        const c = chain[ci]
        const buf = this.writtenClusters.get(c)
        if (!buf) continue
        const dv = new DataView(buf.buffer, buf.byteOffset, buf.byteLength)

        for (let si = 0; si < slotsPerCluster; si++) {
          const globalSlot = ci * slotsPerCluster + si
          const off = si * 32
          const b0 = buf[off]
          if (b0 === 0x00) return // 目录结束
          if (b0 === 0xe5) {
            lfnParts = []
            lfnStartSlot = -1
            continue
          }

          const attr = buf[off + 11]
          if (attr === 0x0f) {
            const seq = b0 & 0x1f
            const isStart = (b0 & 0x40) !== 0
            if (isStart) {
              lfnParts = []
              lfnStartSlot = globalSlot
            } else if (lfnStartSlot < 0) {
              lfnStartSlot = globalSlot
            }
            const chk = buf[off + 13]
            const offsets = [1, 3, 5, 7, 9, 14, 16, 18, 20, 22, 24, 28, 30]
            let part = ''
            for (let k = 0; k < 13; k++) {
              const code = dv.getUint16(off + offsets[k], true)
              if (code === 0x0000 || code === 0xffff) break
              part += String.fromCharCode(code)
            }
            lfnParts.push({ seq, text: part, chk })
            continue
          }

          // 卷标或设备项直接跳过
          if ((attr & 0x08) !== 0) {
            lfnParts = []
            lfnStartSlot = -1
            continue
          }

          const shortSlice = buf.subarray(off, off + 11)
          const chk = lfnChecksum(shortSlice)
          let name = ''
          if (lfnParts.length > 0 && lfnParts.every((p) => p.chk === chk)) {
            lfnParts.sort((a, b) => a.seq - b.seq)
            name = lfnParts.map((p) => p.text).join('')
          }
          if (!name) {
            const ntRes = buf[off + 12]
            let base = String.fromCharCode(...shortSlice.subarray(0, 8)).replace(/\s+$/g, '')
            let ext = String.fromCharCode(...shortSlice.subarray(8, 11)).replace(/\s+$/g, '')
            if (b0 === 0x05) base = String.fromCharCode(0xe5) + base.slice(1)
            if ((ntRes & 0x08) !== 0) base = base.toLowerCase()
            if ((ntRes & 0x10) !== 0) ext = ext.toLowerCase()
            name = ext ? `${base}.${ext}` : base
          }

          const slotStart = lfnStartSlot >= 0 ? lfnStartSlot : globalSlot
          lfnParts = []
          lfnStartSlot = -1

          if (!name || name === '.' || name === '..') continue
          if (IGNORED_SYSTEM_NAMES.has(name.toLowerCase())) continue
          if (name.startsWith('._')) continue

          const clusHi = dv.getUint16(off + 20, true)
          const clusLo = dv.getUint16(off + 26, true)
          const firstCluster = ((clusHi << 16) | clusLo) >>> 0
          const fileSize = dv.getUint32(off + 28, true)
          const wrtTime = dv.getUint16(off + 22, true)
          const wrtDate = dv.getUint16(off + 24, true)
          const modifiedMs = fromDosDateTime(wrtDate, wrtTime)
          const fullPath = prefix ? `${prefix}/${name}` : name

          if ((attr & 0x10) !== 0) {
            if (firstCluster >= 2) {
              walkDir(firstCluster, fullPath, depth + 1)
            }
          } else {
            let fromRemote = true
            if (fileSize === 0 && !prefix && this.frontendNames.has(name.toLowerCase())) {
              fromRemote = false
            } else if (firstCluster >= 2) {
              const ext = this.findHostExtent(firstCluster)
              if (ext && !this.writtenClusters.has(firstCluster)) {
                fromRemote = false
              }
            }
            results.push({
              id: `${dirStartCluster}:${slotStart}:${firstCluster}`,
              name,
              path: fullPath,
              size: fileSize,
              firstCluster,
              dirCluster: dirStartCluster,
              slotStart,
              slotEnd: globalSlot,
              modifiedMs,
              fromRemote,
            })
          }
        }
      }
    }

    walkDir(2, '', 0)
    return results
  }

  // 组装指定文件的零拷贝 Blob 供浏览器一键下载到本地电脑
  extractFileBlob(entry: SharedFileEntry): Blob {
    if (entry.size === 0 || entry.firstCluster < 2) {
      return new Blob([])
    }
    const chain = this.getClusterChain(entry.firstCluster)
    const parts: BlobPart[] = []
    let remaining = entry.size

    for (const c of chain) {
      if (remaining <= 0) break
      const take = Math.min(CLUSTER_SIZE, remaining)
      const written = this.writtenClusters.get(c)
      if (written) {
        parts.push(written.slice(0, take))
      } else {
        const ext = this.findHostExtent(c)
        if (ext) {
          const fOff = (c - ext.startCluster) * CLUSTER_SIZE
          const fEnd = Math.min(ext.file.size, fOff + take)
          if (fEnd > fOff) {
            parts.push(ext.file.slice(fOff, fEnd))
          }
          if (fEnd - fOff < take) {
            parts.push(new Uint8Array(take - Math.max(0, fEnd - fOff)))
          }
        } else {
          parts.push(new Uint8Array(take))
        }
      }
      remaining -= take
    }

    return new Blob(parts, { type: 'application/octet-stream' })
  }

  // 返回被控端写入占用的浏览器稀疏缓存大小（字节）
  getSparseCacheBytes(): number {
    return META_BYTE_LEN + this.writtenClusters.size * CLUSTER_SIZE
  }
}
