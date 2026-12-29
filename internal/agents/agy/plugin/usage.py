"""Project only native model/group quota fields onto the private Link."""
from collections import Counter
from decimal import Decimal, ROUND_HALF_UP
import http.client
import re
import time

from bridge_ipc import readable
from catalog import model_id, sent_at_ms


def _name(value):
    if isinstance(value, str) and readable(value):
        value = value.strip()
        if 0 < len(value) <= 80 and "\ufffd" not in value and "@" not in value and "://" not in value:
            return value


def _minutes(label):
    # QuotaSummaryBucket.window is a string, not an enum. Only accept an
    # explicit duration. How soon a bucket resets says nothing about its size.
    if not isinstance(label, str) or len(label) > 80:
        return 0
    label = re.sub(r" limit(?: remaining)?$", "", label.strip().lower())
    named = {"hourly": 60, "daily": 1440, "weekly": 10080}
    if label in named:
        return named[label]
    match = re.fullmatch(r"([1-9][0-9]{0,7})[ -]?(s|seconds?|m|min(?:utes?)?|h|hours?|d|days?|w|weeks?)", label)
    if not match:
        return 0
    count, unit = match.groups()
    seconds = int(count) * {"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800}[unit[0]]
    return seconds // 60 if seconds % 60 == 0 and seconds <= 365 * 86400 else 0


def _window(name, minutes, row, now):
    fraction = row.get("remainingFraction")
    if (not name or row.get("disabled", False) is not False or "remainingAmount" in row
            or type(fraction) not in (int, float) or not 0 <= fraction <= 1):
        return
    reset = 0
    if row.get("resetTime") is not None:
        value = row["resetTime"]
        stamp = sent_at_ms(value) if isinstance(value, str) else None
        if stamp is None or stamp // 1000 <= now:
            return
        reset = stamp // 1000
    percent = int((Decimal(str(fraction)) * 100).to_integral_value(rounding=ROUND_HALF_UP))
    return dict(model=name, window_minutes=minutes, remaining=percent, resets_at=reset)


def _groups(reply, now):
    summary = reply.get("response")
    groups = summary.get("groups") if isinstance(summary, dict) else None
    if not isinstance(groups, list):
        return
    # The phone groups periods by display name. Reject collisions before
    # flattening, even when the groups have entirely different periods.
    names = Counter(_name(g.get("displayName")) for g in groups if isinstance(g, dict))
    for group in groups:
        if not isinstance(group, dict) or not isinstance(group.get("buckets"), list):
            continue
        name = _name(group.get("displayName"))
        if not name or names[name] != 1:
            continue
        for bucket in group["buckets"]:
            if isinstance(bucket, dict):
                minutes = _minutes(bucket.get("window")) or _minutes(bucket.get("displayName"))
                yield _window(name, minutes, bucket, now)


def _models(reply, now):
    rows = reply.get("clientModelConfigs")
    if not isinstance(rows, list):
        return
    rows = [r for r in rows if isinstance(r, dict) and r.get("disabled", False) is False]
    labels = Counter(_name(r.get("label")) for r in rows)
    for row in rows:
        quota = row.get("quotaInfo")
        if not isinstance(quota, dict):
            continue
        label = _name(row.get("label"))
        if not label or labels[label] > 1:
            model = row.get("modelId")
            label = _name(model) if model_id(model) else None
        # ClientModelConfig.QuotaInfo has no period or group membership.
        yield _window(label, 0, quota, now)


def read_usage(native):
    # Prefer one desktop summary. Never combine it with an independent catalog
    # read, infer groups from equal fractions, or force an account refresh.
    for method, payload, parse in (
        ("RetrieveUserQuotaSummary", {"request": {}, "forceRefresh": False}, _groups),
        ("GetCascadeModelConfigData", {}, _models),
    ):
        try:
            reply = native(method, payload, timeout=1.5)
        except (OSError, ValueError, KeyError, http.client.HTTPException):
            continue
        if not isinstance(reply, dict) or reply.get("errorMessage"):
            continue
        # Two quotas for the same label and period cannot be distinguished.
        unique = {}
        for row in parse(reply, int(time.time())):
            if row:
                key = row["model"], row["window_minutes"]
                unique[key] = None if key in unique else row
        windows = [row for row in unique.values() if row]
        if windows:
            return dict(windows=windows[:32])
