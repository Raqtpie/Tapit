"""Offline tests of the installed helper boundary. Never start a real agent."""
from pathlib import Path
import sys
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "plugin"))
import link_rpc as rpc

path = "/fixture/agentapi"
with patch.object(rpc.shutil, "which", return_value=path):
    for help_text, expected in (
        ("  send-message <id> <prompt>", None),
        ("  get-conversation-metadata-extra <id>", None),
        ("  get-conversation-metadata <conversation_id>", path),
    ):
        rpc.metadata_tool.cache_clear()
        with patch.object(rpc, "_agentapi_output", return_value=help_text) as read:
            assert rpc.metadata_tool() == rpc.metadata_tool() == expected
            read.assert_called_once_with([path, "--help"], 2, 32768)
    rpc.metadata_tool.cache_clear()
    with patch.object(rpc, "_agentapi_output", side_effect=rpc.LinkFailure("host_rejected")):
        assert rpc.metadata_tool() is None
    rpc.metadata_tool.cache_clear()

with patch.object(rpc, "_agentapi_output") as read:
    for bad in ("--help", "", "../session", None):
        try:
            rpc.created_metadata(path, bad)
        except rpc.LinkFailure as exc:
            assert exc.code == "session_unverified"
        else:
            raise AssertionError("invalid target")
    read.assert_not_called()

for code, timeout, expected in (
    ("print('x'*2048)", 3, "invalid_data"),
    ("import time; time.sleep(5)", 0.1, "host_timeout"),
    ("import sys; print('private'); sys.exit(1)", 3, "host_rejected"),
):
    try:
        rpc._agentapi_output([sys.executable, "-IB", "-c", code], timeout, 1024)
    except rpc.LinkFailure as exc:
        assert exc.code == expected and "private" not in str(exc)
    else:
        raise AssertionError("invalid helper output")
print("PASS Sidecar capability selection, canonical session ID, bounded output and failure isolation")
