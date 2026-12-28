"""Parser regression tests using only synthetic, bounded messages."""
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/"plugin"))
from agy_wire import (MAX_FIELDS, MAX_SIZE, field, repeated, sole_interaction, visible,
                      desktop_permission, passive_pretools, permission_choices)


def bad(raw, key=1, kind=0):
    try:
        field(raw, key, kind)
    except ValueError:
        return
    raise AssertionError("ambiguous or invalid value accepted")


assert field(b"\x08\x00",1,0) == 0 and field(b"",1,0) is None
assert field(b"\x08"+b"\xff"*9+b"\x01",1,0) == 2**64-1
assert field(b"\x09abcdefgh",1,1)==b"abcdefgh"
assert field(b"\x0dabcd",1,5)==b"abcd"
assert repeated(b"\x0a\x01a\x0a\x01b",1,2)==[b"a",b"b"]
assert field(b"\x0a\x01a\x0a\x01b",1)==b"b"
permission = b"\xaa\x01\x01x"
question = b"\xb2\x01\x01y"
assert sole_interaction(permission,21)==b"x" and sole_interaction(question,22)==b"y"
for expected, request in ((21,permission),(22,question)):
    for other in (permission,question,b"\x1a\x00",b"\x9a\x01\x00",b"\xba\x01\x00",b"\xff"):
        assert sole_interaction(request+other,expected) is None
        assert sole_interaction(other+request,expected) is None
assert visible(b"\xa2\x01\x03\x0a\x01a\xa2\x01\x03\x0a\x01b")=="b"
assert visible(b"\xa2\x01\x03\x42\x01a\xa2\x01\x03\x0a\x01b")=="b"
assert visible(b"\xa2\x01\x03\x0a\x01a\x08")==""
assert visible(b"\xa2\x01\x02\x0a\x03\xa2\x01\x03\x0a\x01b")==""
assert visible(b"\xa2\x01\x03\x0a\x01\xff")==""
bad(b"\x0a\x01a\x0a\x01b",1,2)
bad(b"\x08\x01\x08\x02")
bad(b"\x0a\x01a")
bad(b"\x08"+b"\xff"*9+b"\x02")
bad(b"\x08"+b"\x80"*10+b"\x00")
bad(b"\x80\x80\x80\x80\x10\x00")
bad(b"\x08\x00"*(MAX_FIELDS+1))
bad(b"\x08\x00"*(MAX_SIZE//2+1))
for raw in (b"\x00", b"\x01", b"\x03", b"\x0b", b"\x0c", b"\x0e", b"\x0f", b"\x08",
            b"\x10\x80", b"\x11x", b"\x15xy", b"\x12\x04abc", b"\x08\x01\x10"):
    bad(raw)
print("PASS protobuf bounded varints, sizes, repeated values, submessage merging and strict selectors")


def varint(n):
    return bytes([n]) if n < 128 else bytes([(n & 127) | 128]) + varint(n >> 7)


def message(key, value):
    if isinstance(value, int):
        return varint(key << 3) + varint(value)
    return varint(key << 3 | 2) + varint(len(value)) + value


source = message(1, 5)
assert desktop_permission(source) and not desktop_permission(None)
for bad_source in (source + source, message(1, 6), message(1, b"5"), source + message(2, b"extra")):
    assert not desktop_permission(bad_source)
passive = message(4, b"allow")
chain = message(34, passive)
assert passive_pretools(chain * 2) == 2
for result in (passive + passive, passive + message(5, b"other"), message(4, b"ask"), message(4, 1)):
    assert not passive_pretools(chain + message(34, result))
packed = message(8, varint(1) + varint(2))
assert permission_choices(b"") == ()
assert permission_choices(packed) == permission_choices(message(8, 1) + message(8, 2)) == (1, 2)
assert permission_choices(message(8, 1) + message(8, varint(200))) == (1, 200)
assert permission_choices(message(8, varint(2) + varint(1))) == (2, 1)
for raw in (packed + message(8, 2), message(8, 0), message(8, b""), message(8, b"\x80"),
            message(8, b"\x80" * 10 + b"\x01"), packed[:-1]):
    try:
        permission_choices(raw)
    except ValueError:
        continue
    raise AssertionError("invalid scope filter accepted")
print("PASS strict nested desktop triggers and passive hooks, packed and unpacked permission scopes")
