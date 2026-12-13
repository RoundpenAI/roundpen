"""Disposable Chat Completions and HTTPS Git fixtures for the Compose test."""

import base64
import json
import socket
import ssl
import subprocess
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path


ISOLATED = """set -eu
test "$(wc -l < /proc/net/route)" -eq 1
if timeout 3 bash -c 'exec 3<>/dev/tcp/FIXTURE_IP/8443' 2>/dev/null; then exit 1; fi
if env | grep -q 'pat-fixture'; then exit 1; fi
"""

COMPILE = """
git clone -q https://model:8443/source.git checkout
if rg --hidden --no-ignore -q 'pat-fixture' .; then exit 1; fi
cd checkout
cc main.c -o test
./test
echo compiled > result.txt
cat result.txt
"""

OFFLINE = """
if git ls-remote https://model:8443/source.git 2>/dev/null; then exit 1; fi
echo offline
"""


class Model(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/v1/chat/completions" or self.headers.get("Authorization") != "Bearer test-only":
            return self.send_error(400)
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        last = payload["messages"][-1]
        if last["role"] == "user":
            reason = "tool_calls"
            offline = "check offline" in last["content"]
            command = ISOLATED.replace("FIXTURE_IP", socket.gethostbyname(socket.gethostname()))
            command += OFFLINE if offline else COMPILE
            message = {"role": "assistant", "tool_calls": [{
                "id": "offline" if offline else "compile", "type": "function",
                "function": {"name": "Bash", "arguments": json.dumps({"command": command})},
            }]}
        else:
            reason = "stop"
            message = {"role": "assistant", "content": "received tool result"}
        reply = json.dumps({"choices": [{"finish_reason": reason, "message": message}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(reply)))
        self.end_headers()
        self.wfile.write(reply)


class Git(BaseHTTPRequestHandler):
    """Read-only Git Smart HTTP, served only to authorized proxy requests."""

    def do_GET(self):
        if self.path != "/source.git/info/refs?service=git-upload-pack":
            return self.send_error(404)
        self.rpc("advertisement", ["--advertise-refs"], b"001e# service=git-upload-pack\n0000")

    def do_POST(self):
        if self.path != "/source.git/git-upload-pack":
            return self.send_error(404)
        self.rpc("result", [], b"")

    def rpc(self, kind, args, prefix):
        expected = "Basic " + base64.b64encode(b"git:pat-fixture-only").decode()
        if self.headers.get("Authorization") != expected:
            return self.send_error(403)
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        output = subprocess.check_output(["git", "upload-pack", "--stateless-rpc", *args, "source"], input=body)
        self.send_response(200)
        self.send_header("Content-Type", "application/x-git-upload-pack-" + kind)
        self.end_headers()
        self.wfile.write(prefix + output)


if __name__ == "__main__":
    subprocess.run(["git", "init", "-q", "source"], check=True)
    Path("source/main.c").write_text("int main(void) { return 0; }\n")
    subprocess.run(["git", "-C", "source", "add", "main.c"], check=True)
    subprocess.run(["git", "-C", "source", "-c", "user.name=Test", "-c", "user.email=test@example.com",
                    "commit", "-qm", "initial"], check=True)
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-keyout", "key.pem", "-out", "/trust/git.pem", "-subj", "/CN=model",
                    "-addext", "subjectAltName=DNS:model"], check=True)
    tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    tls.load_cert_chain("/trust/git.pem", "key.pem")
    git = HTTPServer(("0.0.0.0", 8443), Git)
    git.socket = tls.wrap_socket(git.socket, server_side=True)
    threading.Thread(target=git.serve_forever, daemon=True).start()
    HTTPServer(("0.0.0.0", 8080), Model).serve_forever()
