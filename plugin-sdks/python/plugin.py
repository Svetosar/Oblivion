# SPDX-License-Identifier: AGPL-3.0-or-later
"""Minimal Tier-2 Python starter plugin for the Oblivion WASI JSON ABI."""

import json


def handle(kind: int, payload: bytes) -> bytes:
    # kind: 1 = HTTP API, 2 = Public HTTP, 3 = Hook Action, 4 = Hook Filter
    req = json.loads(payload.decode("utf-8")) if payload else {}
    if kind == 1:
        return json.dumps({
            "status": 200,
            "body": {"plugin": "python_demo", "echo": req.get("path", "/")},
        }).encode("utf-8")
    return payload
