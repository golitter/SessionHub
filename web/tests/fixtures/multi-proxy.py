#!/usr/bin/env python3
"""Linux fixture for multi-proxy.cjs. Simulate only the native assistant APIs."""

import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

for key in ("SESSIONHUB_TOKEN", "SESSIONHUB_PROXY_TOKEN", "SESSIONHUB_MAIL_CONFIG"):
    assert key not in os.environ, f"unexpected assistant environment key {key}"

worker = os.environ["FIXTURE_WORKER"]
home = Path(os.environ["FIXTURE_HOME"])
store = home / "sessions.json"


def read():
    if store.exists():
        return json.loads(store.read_text())
    return {"same": {"cwd": os.environ["FIXTURE_PROJECT"], "rows": [["seed", "initial"]]}}


def save(sessions):
    # The Codex adapter starts a process for each operation, including concurrent reads.
    temp = store.with_suffix(".tmp")
    temp.write_text(json.dumps(sessions))
    temp.replace(store)


def create(sessions, params):
    cwd = params["cwd"]
    assert Path(cwd).is_dir()
    sid = f"fresh{len(sessions)}"
    sessions[sid] = {"cwd": cwd, "rows": []}
    save(sessions)
    return sid


def blocks(text):
    return [{"type": "text", "text": text}]


def reply(text):
    if text == "generate report":
        return "Created [report](./report.md), `summary.py` and [PDF](report.pdf)."
    return f"{worker} replied to {text}"


def turn(n, text):
    return {
        "id": f"t{n}",
        "status": "completed",
        "items": [
            {"type": "userMessage", "content": blocks(text)},
            {"type": "agentMessage", "text": reply(text)},
            *([{"type": "commandExecution", "id": "cmd", "command": "git status PRIVATE", "status": "completed"}]
              if text == "first 1" else []),
        ],
    }


def emit(**message):
    print(json.dumps(message), flush=True)


def codex():
    for line in sys.stdin:
        request = json.loads(line)
        method = request["method"]
        if method == "initialized":
            continue
        sessions = read()
        p = request.get("params", {})
        sid = p.get("threadId")
        rid = request["id"]
        if method == "initialize":
            result = {}
        elif method == "thread/list":
            result = {
                "data": [
                    {"id": i, "name": f"{worker} {i}", "cwd": session["cwd"]}
                    for i, session in sessions.items()
                    if not p.get("cwd") or p["cwd"] == session["cwd"]
                ]
            }
        elif method == "thread/read":
            result = {"thread": {"id": sid, "cwd": sessions[sid]["cwd"]}}
        elif method == "thread/turns/list":
            turns = [turn(n, text) for n, (text, _) in enumerate(sessions[sid]["rows"])]
            for n, row in enumerate(sessions[sid]["rows"]):
                if isinstance(row[1], list):
                    turns[n]["items"][0]["content"].extend(row[1])
                if row[0] == "recover" and not (home / "continued").exists():
                    turns[n].update(status="inProgress")
                    turns[n]["items"].pop()
                if row[0] == "stop here":
                    turns[n].update(status="interrupted", completedAt=100)
                    turns[n]["items"].pop()
            result = {"data": turns[::-1]}
        elif method in ("thread/start", "thread/resume"):
            if method == "thread/start":
                sid = create(sessions, p)
            elif (home / "busy").exists():
                emit(
                    id=rid,
                    error={"code": -32600, "message": f"thread {sid} already has an active writer"},
                )
                continue
            result = {"thread": {"id": sid, "cwd": sessions[sid]["cwd"]}}
            if method == "thread/start" and "sandbox" in p:
                assert p["sandbox"] == "workspace-write" and p["approvalsReviewer"] == "user"
                result.update(sandbox={"type": "workspaceWrite"}, approvalsReviewer="user", approvalPolicy="on-request")
        elif method == "thread/queue/add":
            with (home / "queued").open("a") as log:
                print(sid, p["input"][0]["text"], file=log)
            result = {"queuedSubmission": {"id": "receipt", **p}}
        elif method == "turn/start":
            text = p["input"][0]["text"]
            rows = sessions[sid]["rows"]
            answer = turn(len(rows), text)
            rows.append([text, p["input"][1:] or None])
            save(sessions)
            if text == "stop here":
                emit(id=rid, result={"turn": {"id": answer["id"], "status": "inProgress"}})
                interrupt = json.loads(sys.stdin.readline())
                assert interrupt["method"] == "turn/interrupt"
                assert interrupt["params"] == {"threadId": sid, "turnId": answer["id"]}
                emit(id=interrupt["id"], result={})
                emit(method="turn/completed", params={"threadId": sid, "turn": {"id": answer["id"], "status": "interrupted"}})
                continue
            emit(id=rid, result={"turn": {"id": answer["id"], "status": "inProgress"}})
            if text == "recover":
                for _ in range(400):
                    if (home / "release").exists():
                        break
                    time.sleep(.05)
                else:
                    raise RuntimeError("test did not release the turn")
                (home / "continued").touch()
            if text == "disconnect":
                # Wait for the proxy to close stdio after accepting the prompt.
                sys.stdin.readline()
                return
            ids = {"threadId": sid, "turnId": answer["id"]}
            if text in ("approve once", "deny once"):
                emit(id="ask", method="item/commandExecution/requestApproval", params={
                    **ids, "itemId": "command-1", "cwd": sessions[sid]["cwd"],
                    "command": "echo approval-fixture", "reason": "test scope",
                    "availableDecisions": ["accept", "decline"],
                })
                response = json.loads(sys.stdin.readline())
                assert response["id"] == "ask"
                expected = "accept" if text == "approve once" else "decline"
                assert response["result"] == {"decision": expected}
                with (home / "approvals").open("a") as log:
                    print(sid, expected, file=log)
            if text == "first 1":
                emit(method="item/completed", params={**ids, "item": answer["items"][2]})
            emit(method="item/completed", params={**ids, "item": answer["items"][1]})
            emit(method="turn/completed", params={**ids, "turn": answer})
            continue
        else:
            raise ValueError(method)
        emit(id=rid, result=result)


def records(rows):
    result = []

    def event(kind, **data):
        result.append({"event": {"type": kind, "seq": len(result) + 1, "data": data}})

    for n, (text, rid) in enumerate(rows, 1):
        event("turn/start", turn=n)
        event("user/message", source={"kind": "user", "rpcId": rid}, content=blocks(text))
        if text == "recover" and not (home / "continued").exists():
            continue
        if text == "first 1":
            event("tool/call", callId="step", name="bash", arguments=json.dumps({"command": "go test PRIVATE"}))
            event("tool/result", message={"toolCallId": "step", "isError": False})
        event("assistant/message", message={"content": blocks(reply(text))})
        event("turn/end", reason={"kind": "completed"})
    return result


def dsh(method, p):
    sessions = read()
    sid = p.get("address", p).get("sessionId")
    if method == "session/list":
        return {
            "items": [
                {
                    "sessionId": i,
                    "cwd": session["cwd"],
                    "projections": {"kind": "sequenced", "values": {"title": f"{worker} {i}", "permissions": {"currentValue": "workspace-write"}}},
                }
                for i, session in sessions.items()
            ]
        }
    if method == "session/events":
        return {"records": records(sessions[sid]["rows"]), "hasMore": False}
    if method == "session/projections":
        return {"kind": "sequenced", "values": {"permissions": {"currentValue": "workspace-write"}}}
    if method == "session/create":
        return {"sessionId": create(sessions, p)}
    if method == "session/prompt":
        sessions[sid]["rows"].append([p["content"][0]["text"], p["requestId"]])
        save(sessions)
        return {"accepted": True}
    if method == "session/wait":
        if sessions[sid]["rows"][-1][0] == "recover":
            if not (home / "release").exists():
                time.sleep(.1)
                return {"reason": "timeout", "state": {"cursor": len(records(sessions[sid]["rows"]))}}
            (home / "continued").touch()
        return {"reason": "idle"}
    raise ValueError(method)


class Host(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(303)
        self.send_header("Set-Cookie", "fixture=ok; Path=/")
        self.send_header("Location", "/")
        self.end_headers()

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        result = dsh(request["method"], request["payload"]["args"].get("request", {}))
        self.send_response(200)
        self.end_headers()
        self.wfile.write(
            json.dumps({"rpcId": request["rpcId"], "result": {"ok": True, "value": result}}).encode()
        )


if sys.argv[1] == "app-server":
    codex()
else:
    assert "web" in sys.argv
    with HTTPServer(("127.0.0.1", 0), Host) as host:
        print(f"dsh web: http://127.0.0.1:{host.server_port}/?fixture=test", flush=True)
        host.serve_forever()
