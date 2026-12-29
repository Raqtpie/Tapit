"""Bounded reader for AGY's protobuf subset. No generated schemas or runtime dependency."""

import base64

MAX_SIZE = 4 << 20
MAX_FIELDS = 65536


def _varint(data, pos):
    value = 0
    for shift in range(0, 70, 7):
        if pos >= len(data):
            raise ValueError("truncated varint")
        b = data[pos]
        pos += 1
        if shift == 63 and b > 1:
            raise ValueError("overflowing varint")
        value |= (b & 127) << shift
        if b < 128:
            return value, pos
    raise ValueError("invalid varint")


def _fields(raw):
    """Decode a bounded protobuf message, including wire types and field numbers."""
    if not isinstance(raw, bytes) or len(raw) > MAX_SIZE:
        raise ValueError("invalid message")
    yield from _walk_fields(raw)


def _walk_fields(raw):
    pos = 0
    for _ in range(MAX_FIELDS):
        if pos == len(raw):
            return
        tag, pos = _varint(raw, pos)
        key, kind = tag >> 3, tag & 7
        if not 1 <= key < 1 << 29 or kind not in (0, 1, 2, 5):
            # AGY does not use the obsolete group wire types.
            raise ValueError("invalid field")
        if kind == 0:
            value, pos = _varint(raw, pos)
        else:
            if kind == 2:
                size, pos = _varint(raw, pos)
            else:
                size = 8 if kind == 1 else 4
            if size > len(raw) - pos:
                raise ValueError("truncated field")
            value = raw[pos:pos + size]
            pos += size
        yield key, kind, value
    if pos != len(raw):
        raise ValueError("too many fields")


def repeated(raw, target, wire):
    """Read all occurrences and validate the whole enclosing record, including its tail."""
    if not 1 <= target < 1 << 29 or wire not in (0, 1, 2, 5):
        raise ValueError("invalid selector")
    result = []
    for key, kind, value in _fields(raw):
        if key == target:
            if kind != wire:
                raise ValueError("wrong field type")
            result.append(value)
    return result


def field(raw, target, strict_wire=None):
    """Strings use protobuf last-one-wins. Authorization fields must be unique."""
    values = repeated(raw, target, 2 if strict_wire is None else strict_wire)
    if strict_wire is None:
        return values[-1] if values else b""
    if len(values) > 1:
        raise ValueError("ambiguous identity or policy")
    return values[0] if values else None


def sole_interaction(raw, target):
    """RequestedInteraction is a oneof. Never ignore another arm in the same request."""
    if target not in (21, 22) or not isinstance(raw, bytes) or not raw or len(raw) > MAX_SIZE:
        return None
    tag, pos = _varint(raw, 0)
    if tag != ((target << 3) | 2):
        return None
    length, pos = _varint(raw, pos)
    if length != len(raw) - pos:
        return None
    return raw[pos:]


def visible(data):
    # Merge repeated planner submessages in wire order. Validate each fragment
    # independently so a malformed tail cannot consume the next message's tag.
    try:
        first = alternate = b""
        for message in repeated(data or b"", 20, 2):
            if not message:
                continue
            values = repeated(message, 1, 2)
            if values:
                first = values[-1]
            values = repeated(message, 8, 2)
            if values:
                alternate = values[-1]
        return (first or alternate).decode("utf-8")
    except ValueError:
        return ""


def desktop_permission(source):
    """Only the unmodified default fallback, never a forced or policy prompt."""
    # PermissionTriggerSource.type = TYPE_DEFAULT_FALLBACK, no extra detail.
    return bool(source) and list(_fields(source)) == [(1, 0, 5)]


def passive_pretools(meta):
    """Count only a wholly passive chain, including after a plugin reload."""
    results = repeated(meta,34,2)
    if not results or any(list(_fields(v)) != [(4, 2, b"allow")] for v in results):
        return 0
    return len(results)


def permission_choices(permission):
    """Accept both protobuf encodings of a repeated enum, never widening a filter."""
    choices = []

    def add(value):
        if len(choices) >= 16 or value in choices or value < 1:
            raise ValueError("invalid permission choice")
        choices.append(value)

    for key, kind, raw in _fields(permission):
        if key != 8:
            continue
        if kind == 0:
            add(raw)
        elif kind == 2 and 0 < len(raw) <= 16:
            pos = 0
            while pos < len(raw):
                value, pos = _varint(raw, pos)
                add(value)
        else:
            raise ValueError("invalid permission filter")
    return tuple(choices)


# Only the user-media reader gets a higher payload bound. A legacy base64
# image takes 4/3 its size on disk. Never enlarge the generic protobuf parser.
INPUT_IMAGE_LIMIT = 16 << 20
INPUT_PAGE_LIMIT = 32 << 20
INPUT_STEP_LIMIT = 44 << 20
IMAGE_TYPES = (b"image/jpeg", b"image/png", b"image/gif", b"image/webp")


def _input_fields(raw, wanted, repeated=(), strict=False):
    # Walk a memoryview so neither inline media nor unrelated context is
    # copied while validating a large step. Never expose the protobuf itself.
    if len(raw) > INPUT_STEP_LIMIT:
        raise ValueError()
    values = {}
    for key, kind, value in _walk_fields(raw):
        if key not in wanted:
            if strict:
                raise ValueError()
            continue
        if kind != wanted[key]:
            raise ValueError()
        if key in repeated:
            entries = values.setdefault(key, [])
            if len(entries) >= 128:
                raise ValueError()
            entries.append(value)
        elif key in values:
            raise ValueError()
        else:
            values[key] = value
    return values


def _image_type(data):
    head = bytes(data[:14])
    if head.startswith(b"\x89PNG\r\n\x1a\n"):
        return b"image/png"
    if head.startswith(b"\xff\xd8\xff"):
        return b"image/jpeg"
    if head.startswith((b"GIF87a", b"GIF89a")):
        return b"image/gif"
    if head[:4] == b"RIFF" and head[8:] == b"WEBPVP":
        return b"image/webp"


def _image(raw, legacy, budget, prefer_data=False):
    # ImageData.base64_data (legacy) or Media.thumbnail / Media.inline_data.
    # Never dereference or export a URI, blob ID, file name or caption.
    if legacy:
        image = _input_fields(raw, {1: 2, 2: 2})
        mime, encoded = image.get(2), image.get(1)
        if mime not in IMAGE_TYPES:
            return
        if not encoded or len(encoded) > (budget + 2) // 3 * 4:
            return b""
        try:
            data = base64.b64decode(encoded, validate=True)
        except ValueError:
            return b""
    else:
        image = _input_fields(raw, {1: 2, 2: 2, 3: 2, 6: 2, 18: 2})
        mime = image.get(1)
        if mime not in IMAGE_TYPES or sum(k in image for k in (2, 3, 18)) > 1:
            return
        if prefer_data and image.get(2) and len(image[2]) <= budget and _image_type(image[2]) == mime:
            return bytes(image[2])
        thumb = image.get(6)
        if thumb and len(thumb) <= budget and _image_type(thumb):
            return bytes(thumb)
        data = image.get(2)
    if data and len(data) <= budget and _image_type(data) == mime:
        return bytes(data)
    return b""  # A confirmed image with no usable preview.


def viewed_images(payload, metadata, item, budget):
    """Completed main-trajectory tool media only. Never follow paths or blob IDs."""
    kind = item["_view"]
    arm = {132: 140, 63: 75, 8: 14}[kind]
    step = _input_fields(memoryview(payload), {1: 0, 4: 0, 5: 2, arm: 2}, strict=True)
    if step.get(1, kind) != kind or step.get(4, 3) != 3 or arm not in step:
        return []
    for meta in (metadata, step.get(5)):
        if meta is None:
            continue
        created = field(bytes(meta), 1, 2)
        if created and item.get("sent_at_ms"):
            seconds, nanos = field(created, 1, 0), field(created, 2, 0) or 0
            # JSONL sometimes records whole seconds while Step metadata
            # includes nanoseconds. Match exactly at the reported precision.
            if not seconds or nanos >= 10**9 or seconds != item["sent_at_ms"] // 1000:
                return []
            if not item.get("_seconds") and nanos // 10**6 != item["sent_at_ms"] % 1000:
                return []
    legacy = False
    if kind == 132:  # Generic.result.media
        result = _input_fields(step[arm], {2: 2}).get(2)
        if not result:
            return []
        media = _input_fields(result, {4: 2}, repeated=(4,)).get(4, ())
    elif kind == 63:  # CaptureBrowserScreenshot
        capture = _input_fields(step[arm], {2: 0, 3: 2, 11: 2})
        if capture.get(2) or (3 in capture) == (11 in capture):
            return []
        legacy = 3 in capture
        media = [capture[3 if legacy else 11]]
    else:  # ViewFile.media_data
        media = _input_fields(step[arm], {15: 2}, repeated=(15,)).get(15, ())
    found = []
    for raw in media:
        data = _image(raw, legacy, min(INPUT_IMAGE_LIMIT, budget), prefer_data=True)
        if data is not None:
            found.append(data)
            budget -= len(data)
    return found


def input_images(payload, metadata, item, budget):
    """Return only explicit user images on the matching transcript step."""
    if not isinstance(payload, bytes):
        return []
    # Step.user_input is a oneof. Reject another step arm in a damaged row.
    step = _input_fields(memoryview(payload), {1: 0, 4: 0, 5: 2, 19: 2}, strict=True)
    if step.get(1, 14) != 14 or step.get(4, 3) != 3 or 19 not in step:
        return []
    # Desktop stores metadata separately. Some exports include it in Step.
    for raw in (metadata, step.get(5)):
        if raw is None:
            continue
        if len(raw) > 65536 or field(bytes(raw), 3, 0) != 4:  # USER_EXPLICIT
            return []
        created = field(bytes(raw), 1, 2)
        if created and item.get("sent_at_ms"):
            seconds = field(created, 1, 0)
            nanos = field(created, 2, 0) or 0
            if not seconds or nanos >= 10**9 or seconds*1000 + nanos//10**6 != item["sent_at_ms"]:
                return []
    if metadata is None and 5 not in step:
        return []
    user = _input_fields(step[19], {1: 2, 2: 2, 3: 2, 5: 2, 9: 2}, repeated=(3, 5, 9))
    if 5 in user and 9 in user:
        return []  # Ambiguous legacy/current copies.
    # A replacement trajectory must not attach its media to an older prompt.
    texts = []
    for chunk in user.get(3, ()):
        part = _input_fields(chunk, {1: 2, 2: 2})
        if 1 in part and 2 in part:
            return []
        if 1 in part:
            texts.append(part[1])
    if sum(len(x) for x in texts) > 1 << 20:
        return []
    native = b"".join(texts) or user.get(1) or user.get(2)
    if native and (len(native) > 1 << 20 or bytes(native).decode("utf-8").strip()[:8192] != item["text"]):
        return []
    found = []
    for raw in user.get(9, user.get(5, ())):
        try:
            value = _image(raw, 5 in user, min(INPUT_IMAGE_LIMIT, budget))
        except ValueError:
            continue
        if value is not None:
            found.append(value)
            budget -= len(value)
    return found
