"""Only the current desktop ask_question step may receive an explicit answer."""
from collections import OrderedDict
from dataclasses import dataclass
import hashlib
import json
import os
import re
import threading
import uuid
from agy_wire import sole_interaction
from bridge_ipc import interaction_lookup


def text(value, limit):
    return (isinstance(value, str) and bool(value.strip()) and len(value.encode()) <= limit
            and not re.search(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069]", value))


@dataclass(frozen=True)
class Entry:
    question: str
    options: tuple
    multiple: bool


def entries(spec):
    """Preserve original option order and IDs; never interpret generic tool arguments."""
    if not isinstance(spec, dict) or set(spec) != {"questions"}:
        return
    items = spec["questions"]
    if not isinstance(items, list) or not 1 <= len(items) <= 8:
        return
    result, size = [], 0
    for item in items:
        if not isinstance(item, dict) or set(item) - {
                "question", "options", "isMultiSelect", "selectedOptionIds", "writeInResponse", "skipped"}:
            return
        prompt = item.get("question")
        options = item.get("options", [])
        multi = item.get("isMultiSelect", False)
        if (not text(prompt, 8192) or not isinstance(options, list) or len(options) > 32
                or type(multi) is not bool or item.get("skipped", False) is not False
                or item.get("selectedOptionIds", []) != [] or item.get("writeInResponse", "") != ""):
            return
        size += len(prompt.encode())
        pairs, ids, labels = [], set(), set()
        for option in options:
            if not isinstance(option, dict) or set(option) != {"id", "text"}:
                return
            key, label = option["id"], option["text"]
            if not text(key, 256) or not text(label, 1024) or key in ids or label.strip() in labels:
                return
            pairs.append((key, label))
            ids.add(key)
            labels.add(label.strip())
            size += len(label.encode())
        if size > 32768:
            return
        result.append(Entry(prompt, tuple(pairs), multi))
    return tuple(result)


def responses(items, values):
    """Answer the entire ordered set. Empty entries never mean skip or accept."""
    if not isinstance(values, list) or len(values) != len(items):
        return
    by_id = {}
    for answer in values:
        if (not isinstance(answer, dict) or set(answer) - {"id", "selected", "custom"}
                or not isinstance(answer.get("id"), str) or answer["id"] in by_id):
            return
        by_id[answer["id"]] = answer
    result = []
    for i, item in enumerate(items):
        answer = by_id.get("q" + str(i))
        if not answer:
            return
        selected, custom = answer.get("selected"), answer.get("custom", "")
        if (not isinstance(selected, list) or len(selected) > len(item.options)
                or any(type(k) is not int or not 0 <= k < len(item.options) for k in selected)
                or len(set(selected)) != len(selected) or custom != "" and not text(custom, 2000)
                or not selected and not custom or not item.multiple and len(selected) + bool(custom) != 1
                or any(item.options[k][1].strip() == custom.strip() for k in selected)):
            return
        # AskQuestionInteraction.responses is a repeated AskQuestionEntry.
        # Selection indices are local to Tapit. AGY expects its own option IDs.
        response = {"question": item.question}
        if selected:
            response["selectedOptionIds"] = [item.options[k][0] for k in selected]
        if custom:
            response["writeInResponse"] = custom
        result.append(response)
    return result


class NativeQuestions:
    def __init__(self, root, field):
        self.root = root
        self.field = field
        self.instance = str(uuid.uuid4())
        self.cards = OrderedDict()
        self.lock = threading.Lock()

    def target(self, raw, turn):
        if not raw or len(raw) > 2**20:
            return
        # Strict single waiting_steps entry. Field 22 is ask_question, never
        # permission (21) or elicitation (20).
        slot = self.field(raw, 8, 2)
        if not slot:
            return
        trajectory = self.field(raw, 4, 2).decode("ascii")
        idx = self.field(slot, 2, 0)
        step = self.field(slot, 1, 2)
        kind = self.field(step, 1, 0)
        if (str(uuid.UUID(trajectory)) != trajectory or idx <= int(turn)
                or self.field(step, 4, 0) != 9 or kind not in (None, 132, 138)):
            return
        request = self.field(step, 56, 2)
        if (sole_interaction(request, 22) is None or self.field(step, 28, 2) is not None
                or self.field(step, 147, 2) is not None):
            return
        meta = self.field(step, 5, 2)
        tool = self.field(meta, 4, 2)
        if self.field(meta, 29, 2) is not None or self.field(tool,2,2) not in (None,b"ask_question"):
            return
        # Desktop 2.43.1 can wrap ask_question in a generic step. Field
        # 22 and the original tool must still agree. A generic step alone
        # never authorizes an answer or an unrelated tool operation.
        if ((self.field(step, 140, 2) is not None) != (kind == 132)
                or kind == 132 and self.field(tool, 2, 2) != b"ask_question"
                or self.field(tool, 9, 2) not in (None, b"ask_question")):
            return
        call = self.field(tool, 1, 2).decode()
        if text(call, 1024):
            return trajectory, idx, call, kind, hashlib.sha256(request).digest()

    def inspect(self, sid, turn, lookup, native):
        try:
            target = self.target(lookup(), turn)
            if not target:
                return
            trajectory, idx, call, kind, _ = target
            meta = interaction_lookup(native, "GetConversationMetadata", {"conversationId": sid})
            if meta.get("trajectoryId") != trajectory or meta.get("numSteps") != idx + 1:
                return
            step, = interaction_lookup(native, "GetCascadeTrajectorySteps", {
                "cascadeId": sid, "stepOffset": idx, "disableRehydration": True,
            })["steps"]
            request = step.get("requestedInteraction")
            metadata = step["metadata"]
            tool = metadata["toolCall"]
            expected = "CORTEX_STEP_TYPE_GENERIC" if kind == 132 else "CORTEX_STEP_TYPE_ASK_QUESTION"
            if ("runCommand" in step or step.get("type") != expected or step.get("status") != "CORTEX_STEP_STATUS_WAITING"
                    or tool.get("originalName", "ask_question") != "ask_question"
                    or set(request) != {"askQuestion"} or tool.get("name") != "ask_question"
                    or tool.get("id") != call or metadata.get("modifiedToolCall") or step.get("completedInteractions")):
                return
            items = entries(request["askQuestion"])
            if kind == 132:
                # The desktop result wraps the same question set in a
                # protobuf Any. Check its exact type, not just a similar body.
                payload = step.get("generic", {}).get("result", {}).get("payload")
                if ("askQuestion" in step or not isinstance(payload, dict)
                        or payload.get("@type") != "type.googleapis.com/exa.cortex.core.tools.AskQuestion"
                        or {k: v for k, v in payload.items() if k != "@type"} != request["askQuestion"]):
                    return
            elif "generic" in step:
                return
            step_body = step.get("askQuestion")
            if step_body and step_body.get("questions") and entries(step_body) != items:
                return
            if not items or self.target(lookup(), turn) != target:
                return
            return target, items
        except (KeyError, TypeError, ValueError, IndexError, AttributeError):
            return

    def claim(self, sid, target):
        # A lost response must not lead to duplicate submission after restart.
        # The marker stores no question, user response or raw host identifier.
        digest = hashlib.sha256(json.dumps([sid, *target[:3]]).encode()).hexdigest()
        return self.root / ("answered-" + digest)

    def discard(self, sid):
        with self.lock:
            self.cards.pop(sid, None)

    def read(self, sid, turn, lookup, native):
        with self.lock:
            previous = self.cards.get(sid)
        live = self.inspect(sid, turn, lookup, native)
        with self.lock:
            # A slow read must neither erase a newer card nor revive a card
            # another client just withdrew. Same-question reads may coalesce.
            latest = self.cards.get(sid)
            if latest is not previous and (not latest or latest[0] != live or latest[1]["turn_id"] != turn):
                raise ConnectionError("question changed during read")
            return self.card(sid, turn, live)

    def card(self, sid, turn, live):
        if not live or os.path.lexists(self.claim(sid, live[0])):
            self.cards.pop(sid, None)
            return
        cached = self.cards.get(sid)
        if cached and cached[0] == live and cached[1]["turn_id"] == turn:
            return cached[1]
        card = dict(question_id=str(uuid.uuid4()), instance_id=self.instance, session_id=sid,
                    turn_id=turn, call_id=str(uuid.uuid4()), questions=[
                        dict(id="q"+str(i), question=item.question, multiple=item.multiple,
                             allow_custom=True, options=[dict(label=label) for _, label in item.options])
                        for i, item in enumerate(live[1])])
        self.cards[sid] = live, card
        self.cards.move_to_end(sid)
        if len(self.cards) > 128:
            self.cards.popitem(last=False)
        return card

    def answer(self, body, turn, lookup, native):
        sid = body["session_id"]
        with self.lock:
            cached = self.cards.get(sid)
        keys = ("session_id", "turn_id", "question_id", "instance_id", "call_id")
        if (not cached or body.get("turn_id") != turn or set(body) != {*keys, "answers"}
                or any(body.get(key) != cached[1][key] for key in keys)):
            return False
        target, items = cached[0]
        result = responses(items, body["answers"])
        if not result:
            return False
        live = self.inspect(sid, turn, lookup, native)
        with self.lock:
            if self.cards.get(sid) is not cached:
                return False
            self.cards.pop(sid, None)
            if live != cached[0]:
                return False
            try:
                self.claim(sid, target).open("xb").close()
            except FileExistsError:
                return False
        trajectory, idx, _, _, _ = target
        reply = native("HandleCascadeUserInteraction", {
            "cascadeId": sid, "interaction": {"trajectoryId": trajectory, "stepIndex": idx,
                "askQuestion": {"responses": result}},
        })
        # The current native acknowledgement is an empty protobuf response.
        if reply != {}:
            raise ValueError("unconfirmed answer")
        return True
