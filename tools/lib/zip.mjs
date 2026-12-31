import zlib from "node:zlib";

const MAX_ENTRIES = 4096;
const MAX_TOTAL_UNCOMPRESSED_BYTES = 256 * 1024 * 1024;
const DOS_TIME_FIXED = 0x0000; // 00:00:00
const DOS_DATE_FIXED = 0x0021; // 1980-01-01
const FLAG_UTF8 = 0x0800;
const SIG_LOCAL_HEADER = 0x04034b50;
const SIG_CENTRAL_HEADER = 0x02014b50;
const SIG_EOCD = 0x06054b50;
const VERSION_NEEDED = 20;
const VERSION_MADE_BY = 20;
const VERSION_MADE_BY_UNIX = (3 << 8) | 20; // 0x0314 (Unix + ZIP 2.0)
const POSIX_FILE_TYPE_MASK = 0o170000;
const POSIX_REGULAR_FILE = 0o100000;
const POSIX_EXEC_MODE = 0o100755;

const CRC32_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i += 1) {
    let c = i;
    for (let j = 0; j < 8; j += 1) {
      c = (c & 1) ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1);
    }
    table[i] = c >>> 0;
  }
  return table;
})();

export function crc32(buffer) {
  let crc = 0xffffffff;
  for (let i = 0; i < buffer.length; i += 1) {
    crc = CRC32_TABLE[(crc ^ buffer[i]) & 0xff] ^ (crc >>> 8);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function normalizeAndValidateEntryName(name, { allowDirectory = false } = {}) {
  if (typeof name !== "string" || name.length === 0) {
    throw new Error("ZIP entry name must be a non-empty string");
  }
  if (name.includes("\0")) {
    throw new Error(`ZIP entry name contains null byte: ${name}`);
  }
  if (name.includes("\\")) {
    throw new Error(`ZIP entry name must use POSIX separators (no backslash): ${name}`);
  }
  if (name.startsWith("/")) {
    throw new Error(`ZIP entry name must be relative (no leading '/'): ${name}`);
  }
  if (/^[A-Za-z]:/.test(name)) {
    throw new Error(`ZIP entry name must not contain a Windows drive prefix: ${name}`);
  }
  const isDirectory = name.endsWith("/");
  if (isDirectory && !allowDirectory) {
    throw new Error(`ZIP entry name must refer to a file (no trailing '/'): ${name}`);
  }
  const checkTarget = isDirectory ? name.slice(0, -1) : name;
  if (!checkTarget) {
    throw new Error(`ZIP entry name must not be empty: ${name}`);
  }
  const segments = checkTarget.split("/");
  for (const seg of segments) {
    if (!seg || seg === "." || seg === "..") {
      throw new Error(`ZIP entry name contains invalid path segment: ${name}`);
    }
  }
  return { name, isDirectory };
}

function resolveEntryPosixAttributes(entry) {
  let mode = null;
  if (entry.mode !== undefined) {
    if (
      typeof entry.mode !== "number" ||
      !Number.isInteger(entry.mode) ||
      entry.mode < 0 ||
      entry.mode > 0xffff ||
      (entry.mode & POSIX_FILE_TYPE_MASK) !== POSIX_REGULAR_FILE
    ) {
      throw new Error(
        `Invalid POSIX regular file mode for ZIP entry "${entry.name}": ${String(entry.mode)}`,
      );
    }
    mode = entry.mode;
  } else if (entry.executable !== undefined) {
    if (typeof entry.executable !== "boolean") {
      throw new Error(`ZIP entry "${entry.name}" executable flag must be a boolean`);
    }
    if (entry.executable) {
      mode = POSIX_EXEC_MODE;
    }
  }

  if (mode === null) {
    return {
      versionMadeBy: VERSION_MADE_BY,
      externalFileAttributes: 0,
    };
  }
  return {
    versionMadeBy: VERSION_MADE_BY_UNIX,
    externalFileAttributes: ((mode & 0xffff) << 16) >>> 0,
  };
}

/**
 * Creates a deterministic ZIP archive from an array of entries.
 * @param {Array<{ name: string, data: Buffer | Uint8Array, mode?: number, executable?: boolean }>} entries
 * @param {{ compressionLevel?: number }} [options]
 * @returns {Buffer}
 */
export function createDeterministicZip(entries, options = {}) {
  if (!Array.isArray(entries)) {
    throw new Error("createDeterministicZip expects an array of entries");
  }
  if (entries.length > MAX_ENTRIES) {
    throw new Error(`ZIP entry count ${entries.length} exceeds limit of ${MAX_ENTRIES}`);
  }
  if (options !== undefined && (options === null || typeof options !== "object" || Array.isArray(options))) {
    throw new Error("createDeterministicZip options must be an object");
  }
  const compressionLevel = options?.compressionLevel ?? 9;
  if (!Number.isInteger(compressionLevel) || compressionLevel < 0 || compressionLevel > 9) {
    throw new Error(`ZIP compressionLevel must be an integer between 0 and 9 (got ${String(compressionLevel)})`);
  }

  const seen = new Set();
  let totalUncompressed = 0;
  const normalized = entries.map((entry) => {
    if (!entry || typeof entry !== "object") {
      throw new Error("Each ZIP entry must be an object with name and data");
    }
    const { name } = normalizeAndValidateEntryName(entry.name, { allowDirectory: false });
    if (seen.has(name)) {
      throw new Error(`Duplicate ZIP entry name: ${name}`);
    }
    seen.add(name);
    const { versionMadeBy, externalFileAttributes } = resolveEntryPosixAttributes({
      name,
      mode: entry.mode,
      executable: entry.executable,
    });
    const data = Buffer.isBuffer(entry.data)
      ? entry.data
      : Buffer.from(entry.data);
    totalUncompressed += data.length;
    if (totalUncompressed > MAX_TOTAL_UNCOMPRESSED_BYTES) {
      throw new Error(`ZIP uncompressed total exceeds limit of ${MAX_TOTAL_UNCOMPRESSED_BYTES} bytes`);
    }
    return {
      name,
      nameBuf: Buffer.from(name, "utf8"),
      data,
      versionMadeBy,
      externalFileAttributes,
    };
  });

  normalized.sort((a, b) => Buffer.compare(a.nameBuf, b.nameBuf));

  const localParts = [];
  const centralParts = [];
  let offset = 0;

  for (const item of normalized) {
    const checksum = crc32(item.data);
    const deflated = compressionLevel > 0
      ? zlib.deflateRawSync(item.data, { level: compressionLevel })
      : item.data;
    const useDeflate = compressionLevel > 0 && deflated.length < item.data.length;
    const method = useDeflate ? 8 : 0;
    const compressed = useDeflate ? deflated : item.data;

    const localHeader = Buffer.alloc(30);
    localHeader.writeUInt32LE(SIG_LOCAL_HEADER, 0);
    localHeader.writeUInt16LE(VERSION_NEEDED, 4);
    localHeader.writeUInt16LE(FLAG_UTF8, 6);
    localHeader.writeUInt16LE(method, 8);
    localHeader.writeUInt16LE(DOS_TIME_FIXED, 10);
    localHeader.writeUInt16LE(DOS_DATE_FIXED, 12);
    localHeader.writeUInt32LE(checksum, 14);
    localHeader.writeUInt32LE(compressed.length, 18);
    localHeader.writeUInt32LE(item.data.length, 22);
    localHeader.writeUInt16LE(item.nameBuf.length, 26);
    localHeader.writeUInt16LE(0, 28); // extra length

    localParts.push(localHeader, item.nameBuf, compressed);

    const centralHeader = Buffer.alloc(46);
    centralHeader.writeUInt32LE(SIG_CENTRAL_HEADER, 0);
    centralHeader.writeUInt16LE(item.versionMadeBy, 4);
    centralHeader.writeUInt16LE(VERSION_NEEDED, 6);
    centralHeader.writeUInt16LE(FLAG_UTF8, 8);
    centralHeader.writeUInt16LE(method, 10);
    centralHeader.writeUInt16LE(DOS_TIME_FIXED, 12);
    centralHeader.writeUInt16LE(DOS_DATE_FIXED, 14);
    centralHeader.writeUInt32LE(checksum, 16);
    centralHeader.writeUInt32LE(compressed.length, 20);
    centralHeader.writeUInt32LE(item.data.length, 24);
    centralHeader.writeUInt16LE(item.nameBuf.length, 28);
    centralHeader.writeUInt16LE(0, 30); // extra length
    centralHeader.writeUInt16LE(0, 32); // comment length
    centralHeader.writeUInt16LE(0, 34); // disk number start
    centralHeader.writeUInt16LE(0, 36); // internal file attributes
    centralHeader.writeUInt32LE(item.externalFileAttributes, 38); // external file attributes
    centralHeader.writeUInt32LE(offset, 42);

    centralParts.push(centralHeader, item.nameBuf);
    offset += localHeader.length + item.nameBuf.length + compressed.length;
  }

  const centralDirBuffer = Buffer.concat(centralParts);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(SIG_EOCD, 0);
  eocd.writeUInt16LE(0, 4); // disk number
  eocd.writeUInt16LE(0, 6); // disk with central dir
  eocd.writeUInt16LE(normalized.length, 8);
  eocd.writeUInt16LE(normalized.length, 10);
  eocd.writeUInt32LE(centralDirBuffer.length, 12);
  eocd.writeUInt32LE(offset, 16);
  eocd.writeUInt16LE(0, 20); // comment length

  return Buffer.concat([...localParts, centralDirBuffer, eocd]);
}

function findEocdOffset(buffer) {
  const minOffset = Math.max(0, buffer.length - (22 + 0xffff));
  for (let i = buffer.length - 22; i >= minOffset; i -= 1) {
    if (buffer.readUInt32LE(i) === SIG_EOCD) {
      const commentLen = buffer.readUInt16LE(i + 20);
      if (i + 22 + commentLen === buffer.length) {
        return i;
      }
    }
  }
  return -1;
}

/**
 * Reads and validates all entries along with Central Directory metadata from a ZIP buffer.
 * @param {Buffer} buffer
 * @returns {Map<string, { data: Buffer, versionMadeBy: number, externalAttributes: number, mode: number }>}
 */
export function readZipEntryMetadata(buffer) {
  if (!Buffer.isBuffer(buffer) || buffer.length < 22) {
    throw new Error("Invalid ZIP buffer");
  }
  const eocdOffset = findEocdOffset(buffer);
  if (eocdOffset === -1) {
    throw new Error("Invalid ZIP buffer: End of Central Directory record not found");
  }

  const totalEntries = buffer.readUInt16LE(eocdOffset + 10);
  const centralDirSize = buffer.readUInt32LE(eocdOffset + 12);
  const centralDirOffset = buffer.readUInt32LE(eocdOffset + 16);

  if (totalEntries > MAX_ENTRIES) {
    throw new Error(`ZIP entry count ${totalEntries} exceeds limit of ${MAX_ENTRIES}`);
  }
  if (centralDirOffset + centralDirSize > eocdOffset) {
    throw new Error("Invalid ZIP buffer: central directory out of bounds");
  }

  const result = new Map();
  const seenNames = new Set();
  let cursor = centralDirOffset;
  let totalUncompressed = 0;

  for (let i = 0; i < totalEntries; i += 1) {
    if (cursor + 46 > centralDirOffset + centralDirSize) {
      throw new Error("Invalid ZIP buffer: truncated central directory entry");
    }
    if (buffer.readUInt32LE(cursor) !== SIG_CENTRAL_HEADER) {
      throw new Error("Invalid ZIP buffer: bad central directory header signature");
    }

    const versionMadeBy = buffer.readUInt16LE(cursor + 4);
    const method = buffer.readUInt16LE(cursor + 10);
    const expectedCrc = buffer.readUInt32LE(cursor + 16);
    const compressedSize = buffer.readUInt32LE(cursor + 20);
    const uncompressedSize = buffer.readUInt32LE(cursor + 24);
    const nameLen = buffer.readUInt16LE(cursor + 28);
    const extraLen = buffer.readUInt16LE(cursor + 30);
    const commentLen = buffer.readUInt16LE(cursor + 32);
    const externalAttributes = buffer.readUInt32LE(cursor + 38);
    const localOffset = buffer.readUInt32LE(cursor + 42);

    const nameStart = cursor + 46;
    const nameEnd = nameStart + nameLen;
    if (nameEnd + extraLen + commentLen > centralDirOffset + centralDirSize) {
      throw new Error("Invalid ZIP buffer: central directory entry exceeds bounds");
    }

    const rawName = buffer.subarray(nameStart, nameEnd).toString("utf8");
    const { name, isDirectory } = normalizeAndValidateEntryName(rawName, { allowDirectory: true });
    if (seenNames.has(name)) {
      throw new Error(`Invalid ZIP buffer: duplicate entry "${name}"`);
    }
    seenNames.add(name);
    cursor = nameEnd + extraLen + commentLen;

    if (localOffset + 30 > buffer.length || buffer.readUInt32LE(localOffset) !== SIG_LOCAL_HEADER) {
      throw new Error(`Invalid ZIP buffer: bad local file header for "${name}"`);
    }
    const localNameLen = buffer.readUInt16LE(localOffset + 26);
    const localExtraLen = buffer.readUInt16LE(localOffset + 28);
    const dataStart = localOffset + 30 + localNameLen + localExtraLen;
    const dataEnd = dataStart + compressedSize;
    if (dataEnd > buffer.length) {
      throw new Error(`Invalid ZIP buffer: entry data out of bounds for "${name}"`);
    }

    if (isDirectory) {
      if (uncompressedSize !== 0) {
        throw new Error(`Invalid ZIP buffer: directory entry "${name}" must have zero uncompressed size`);
      }
      if (compressedSize !== 0) {
        const compressedData = buffer.subarray(dataStart, dataEnd);
        if (method === 8) {
          const inflated = zlib.inflateRawSync(compressedData, { maxOutputLength: 0 });
          if (inflated.length !== 0) {
            throw new Error(`Invalid ZIP buffer: directory entry "${name}" must be empty`);
          }
        } else {
          throw new Error(`Invalid ZIP buffer: directory entry "${name}" must have zero compressed size`);
        }
      }
      continue;
    }

    totalUncompressed += uncompressedSize;
    if (totalUncompressed > MAX_TOTAL_UNCOMPRESSED_BYTES) {
      throw new Error(`ZIP uncompressed total exceeds limit of ${MAX_TOTAL_UNCOMPRESSED_BYTES} bytes`);
    }

    const compressedData = buffer.subarray(dataStart, dataEnd);
    let data;
    if (method === 0) {
      data = Buffer.from(compressedData);
    } else if (method === 8) {
      const remainingAllowance = Math.max(0, MAX_TOTAL_UNCOMPRESSED_BYTES - (totalUncompressed - uncompressedSize));
      data = zlib.inflateRawSync(compressedData, { maxOutputLength: Math.min(uncompressedSize, remainingAllowance) });
    } else {
      throw new Error(`Unsupported ZIP compression method ${method} for "${name}"`);
    }

    if (data.length !== uncompressedSize) {
      throw new Error(`ZIP size mismatch for "${name}": expected ${uncompressedSize}, got ${data.length}`);
    }
    const actualCrc = crc32(data);
    if (actualCrc !== expectedCrc) {
      throw new Error(`ZIP CRC32 mismatch for "${name}": expected ${expectedCrc.toString(16)}, got ${actualCrc.toString(16)}`);
    }

    const mode = (externalAttributes >>> 16) & 0xffff;
    result.set(name, { data, versionMadeBy, externalAttributes, mode });
  }

  return result;
}

/**
 * Reads and validates all entries from a ZIP buffer.
 * @param {Buffer} buffer
 * @returns {Map<string, Buffer>}
 */
export function readZipEntries(buffer) {
  const metadata = readZipEntryMetadata(buffer);
  const result = new Map();
  for (const [name, entry] of metadata.entries()) {
    result.set(name, entry.data);
  }
  return result;
}
