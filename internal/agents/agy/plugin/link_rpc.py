"""Local Sidecar helpers, Desktop RPC and the bounded Tapit Link protocol."""
from functools import lru_cache
import http.client
import json
import os
import select
import shutil
import socketserver
import sqlite3
import subprocess
import time
from urllib.parse import urlsplit

from bridge_ipc import MAX_REQUEST, unique_fields
from catalog import ModelCatalog
from session_access import canonical
from session_index import sqlite_busy
from session_model import start_selection


class LinkFailure(ValueError):
    """Only fixed reason codes may cross IPC, never host or subprocess text."""

    def __init__(self, code):
        super().__init__(code)
        self.code = code


def failure_code(exc):
    if isinstance(exc, LinkFailure):
        return exc.code
    if isinstance(exc, sqlite3.Error):
        return "index_busy" if sqlite_busy(exc) else "index_unavailable"
    if isinstance(exc, subprocess.TimeoutExpired):
        return "send_timeout"
    if isinstance(exc, TimeoutError):
        return "host_timeout"
    if isinstance(exc, (ConnectionError, http.client.HTTPException)):
        return "host_unavailable"
    if isinstance(exc, OSError):
        return "local_io"
    if isinstance(exc, (KeyError, ValueError, TypeError, IndexError, AttributeError)):
        return "invalid_data"
    return "internal_error"


_METADATA = "get-conversation-metadata"


def _agentapi_output(args, timeout, limit):
    # No shell, files, diagnostic output or unbounded capture. Keep the
    # Desktop-provided Sidecar environment inside the helper process.
    deadline = time.monotonic() + timeout
    with subprocess.Popen(args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL) as proc:
        try:
            data = bytearray()
            while len(data) <= limit:
                left = deadline - time.monotonic()
                if left <= 0 or not select.select([proc.stdout], [], [], left)[0]:
                    raise LinkFailure("host_timeout")
                chunk = os.read(proc.stdout.fileno(), min(64 << 10, limit + 1 - len(data)))
                if not chunk:
                    if proc.wait(timeout=max(0, deadline - time.monotonic())):
                        raise LinkFailure("host_rejected")
                    return data.decode("utf-8")
                data.extend(chunk)
            raise LinkFailure("invalid_data")
        except subprocess.TimeoutExpired as exc:
            raise LinkFailure("host_timeout") from exc
        finally:
            if proc.poll() is None:
                proc.kill()


@lru_cache(maxsize=1)
def metadata_tool():
    """Select before allocation. Never use an RPC to retry a failed read."""
    path = shutil.which("agentapi")
    if not path or not os.path.isabs(path):
        return None
    try:
        help_text = _agentapi_output([path, "--help"], 2, 32768)
    except (OSError, ValueError):
        # A failed capability probe is not a failed conversation read.
        # Older helpers may exit non-zero for --help.
        return None
    if any(line.split()[:1] == [_METADATA] for line in help_text.splitlines()):
        return path
    return None


def created_metadata(path, sid):
    """Read the root identity only. This command does not prove idleness."""
    if not canonical(sid):
        raise LinkFailure("session_unverified")
    try:
        data = _agentapi_output([path, _METADATA, sid], 5, 2 << 20)
        envelope = json.loads(data, object_pairs_hook=unique_fields)
        if not isinstance(envelope, dict) or set(envelope) != {"response"}:
            raise ValueError()
        response = envelope["response"]
        result = response["conversationMetadata"]
        if not isinstance(result, dict) or "error" in response or "error" in result:
            raise ValueError()
        meta = result["metadata"]
        if (not isinstance(meta, dict) or meta.get("rootConversationId") != sid
                or any(meta.get(k) is not None for k in ("remoteControlDetails", "subagentSpec", "cloudOptions"))
                or any(result.get(k, sid) != sid for k in ("conversationId", "cascadeId", "id"))):
            raise ValueError()
        return result
    except LinkFailure:
        raise
    except (ValueError, KeyError, TypeError, RecursionError) as exc:
        raise LinkFailure("session_unverified") from exc


def native(method, payload, *, timeout=5):
    # No request-supplied URL, RPC name, headers, or raw host response crosses IPC.
    if method not in {"CancelCascadeInvocation","ForceStopCascadeTree","ReadProjects","GetCascadeModelConfigData",
                      "RetrieveUserQuotaSummary","GetSlashCommands","SendUserCascadeMessage",
                      "StartCascade","GetConversationMetadata",
                      "CreateWorktree", "AddEnvironmentToProject", "GetProjectTrustStatus",
                      "GetPermissionSettings","UpdateConversationAnnotations","DeleteCascadeTrajectory",
                      "GetCascadeTrajectorySteps","HandleCascadeUserInteraction"}:
        raise ValueError()
    raw = os.environ.get("ANTIGRAVITY_LS_ADDRESS", "")
    endpoint = urlsplit(raw if "://" in raw else "http://" + raw)
    if (endpoint.scheme != "http" or endpoint.hostname not in ("127.0.0.1", "::1", "localhost")
            or endpoint.username or endpoint.password or not endpoint.port):
        return False
    addr = "127.0.0.1" if endpoint.hostname == "localhost" else endpoint.hostname
    c=http.client.HTTPConnection(addr,endpoint.port,timeout=timeout)
    try:
        c.request("POST","/exa.language_server_pb.LanguageServerService/"+method,
                  json.dumps(payload).encode(),
                  {"Content-Type": "application/json", "Connect-Protocol-Version": "1",
                   "x-codeium-csrf-token": os.environ["ANTIGRAVITY_CSRF_TOKEN"]})
        resp=c.getresponse()
        if resp.status!=200:raise LinkFailure("host_rejected")
        return json.loads(resp.read(2097152) or b"{}")
    finally:c.close()


def fetch_catalog(native):
    try:
        return ModelCatalog(native("GetCascadeModelConfigData", {}))
    except (ValueError, OSError, KeyError, http.client.HTTPException):
        # Listing existing sessions must survive an unavailable model provider.
        return None


def resolve_model(native, source, body):
    reply = native("GetCascadeModelConfigData", {})
    if not isinstance(reply, dict):
        raise LinkFailure("host_unavailable")
    try:
        catalog = ModelCatalog(reply)
    except ValueError as exc:
        raise LinkFailure("model_unavailable") from exc
    if body.get("model", "") == "" and body.get("effort", "") == "":
        # Only a new or still-empty conversation calls select_model without
        # an explicit choice. Recheck the same variant after allocation.
        body = start_selection(catalog, source)
        if not body:
            raise LinkFailure("model_unavailable")
    try:
        return catalog.select(body)
    except ValueError as exc:
        raise LinkFailure("model_unavailable") from exc


class RPCHandler(socketserver.StreamRequestHandler):
    def handle(self):
        self.connection.settimeout(3)
        images = ()
        try:
            line = self.rfile.readline(MAX_REQUEST + 1)
            if len(line) > MAX_REQUEST or not line.endswith(b"\n"):
                raise ValueError()
            value = self.route(json.loads(line))
            if value is self.HANDLED:
                return
            result = {"ok": value is not None and value != {"busy":True},
                      "data": value if isinstance(value,dict) else {}}
            # Only the private history client opts into this bounded binary
            # tail. Image bytes never enter a JSON frame or a shared cache.
            images = result["data"].pop("_input_images", ())
            if images:
                result["data"]["input_images"] = [dict(step=i, size=len(data)) for i, data in images]
            if value is None:
                result["error"] = "not_available"
        except Exception as exc:
            images = ()
            result = {"ok": False, "error": failure_code(exc)}
            if getattr(exc, "not_submitted", False):
                result["data"] = {"not_submitted": True}
        try:
            self.wfile.write(json.dumps(result, ensure_ascii=False).encode()+b"\n")
            for _, data in images:
                self.wfile.write(data)
        except OSError:
            pass

    # Steering handoff writes its own response and waits for a receipt.
    HANDLED = object()

    def route(self, request):
        raise NotImplementedError
