"""Offline checks for Tapit's single-ABI ARM64 release APK, before or after signing."""
import argparse
import struct
import zipfile
from pathlib import Path


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def check_library(stream, apk, entry):
    name = entry.filename
    require(name.startswith('lib/arm64-v8a/'), f'Unexpected ABI in {name}')
    require(entry.compress_type == zipfile.ZIP_STORED, f'Compressed library {name}')
    # A ZIP local header can have a different extra field than the directory.
    stream.seek(entry.header_offset + 26)
    lengths = struct.unpack('<HH', stream.read(4))
    require((stream.tell() + sum(lengths)) % 16384 == 0, f'APK alignment failed for {name}')
    data = apk.read(entry)
    require(data[:6] == b'\x7fELF\x02\x01', f'Expected a little-endian ELF64 file in {name}')
    offset, = struct.unpack_from('<Q', data, 32)
    stride, count = struct.unpack_from('<HH', data, 54)
    headers = (struct.unpack_from('<IIQQQQQQ', data, offset + i * stride) for i in range(count))
    loads = [h for h in headers if h[0] == 1]
    require(loads and all(h[-1] >= 16384 and (h[2] - h[3]) % 16384 == 0 for h in loads),
            f'ELF alignment failed for {name}')
    if name.endswith('/libtapit.so'):
        require(b'Java_dev_tapit_core_TapitCore_exchange' in data, 'Tapit JNI entry point missing')


def check(path):
    size = path.stat().st_size
    with path.open('rb') as stream, zipfile.ZipFile(stream) as apk:
        require(apk.testzip() is None, 'Invalid APK archive')
        names = apk.namelist()
        for name in names:
            require('mlkit' not in name.lower() and 'barhopper' not in name.lower() and
                    not name.endswith(('.tflite', '/libgifimage.so', '/libstatic-webp.so')),
                    f'Unexpected scanner or decoder artifact {name}')
        require('lib/arm64-v8a/libtapit.so' in names, 'Tapit Go library missing')
        libs = [entry for entry in apk.infolist() if entry.filename.endswith('.so')]
        for entry in libs:
            check_library(stream, apk, entry)
        dex = b''.join(apk.read(name) for name in names if name.endswith('.dex'))
        require(b'Ldev/tapit/core/TapitCore;' in dex, 'Tapit JNI class missing from DEX')
        require(b'MlKitInitProvider' not in dex, 'ML Kit auto-initialization is present')
        require(b'requestCameraPermission' in dex and b'requestCameraPermission' in apk.read('assets/index.android.bundle'),
                'Camera permission method missing from app or native module')
    require(size <= 32_000_000, f'ARM64 APK exceeds 32 MB ({size} bytes)')
    print(f'ARM64 APK {size:,} bytes, {len(libs)} libraries aligned to 16 KiB')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('apk', type=Path)
    check(parser.parse_args().apk)
