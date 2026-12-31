#!/usr/bin/env python3
"""Isolated panel-safety smoke for a freshly built Linkgate kernel.

Standard-library only, Python 3.10+. The kernel runs with private 0700 HOME,
TMPDIR and config/data directories; every listener and fake upstream is on
127.0.0.1 with a dynamic port and no proxy. The kernel-generated admin token is
read inside this process and never stored in results or printed. The work
directory is kept for inspection and is not deleted automatically.
"""
import argparse
import http.client
import json
import os
from pathlib import Path
import re
import signal
import socket
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

API = "/__linkgate/v1"
YAML_TYPE = "application/yaml; charset=utf-8"
JSON_TYPE = "application/json"


class Reply:
    def __init__(self, status, headers, body):
        self.status = status
        self.headers = headers
        self.body = body
        self.text = body.decode("utf-8", "replace")

    def json(self):
        return json.loads(self.text)


class Recorder:
    def __init__(self, label):
        self.label = label
        self.lock = threading.Lock()
        self.requests = 0
        self.full_reads = 0
        self.headerless = 0
        self.paths = []

    def snapshot(self):
        with self.lock:
            return self.requests, self.full_reads, self.headerless


class MockUpstream(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"

    def do_GET(self):
        self._serve()

    def do_POST(self):
        self._serve()

    def _serve(self):
        raw_len = self.headers.get("Content-Length", "0")
        length = int(raw_len) if raw_len.isdigit() else 0
        body = self.rfile.read(length) if length else b""
        rec = self.server.recorder
        path_only = self.path.split("?", 1)[0]
        with rec.lock:
            rec.requests += 1
            if len(body) == length:
                rec.full_reads += 1
            rec.paths.append(self.path)
        if self.command == "POST" and path_only == "/drop":
            with rec.lock:
                rec.headerless += 1
            self.close_connection = True
            return
        raw = rec.label.encode("ascii")
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; charset=utf-8")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def log_message(self, *args):
        pass


def check(condition, message, passed, key=None):
    if not condition:
        raise AssertionError(message)
    if key is not None:
        passed[key] = True


def reserve_ports(count, avoid=(8765, 8766)):
    socks = []
    while len(socks) < count:
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
        if port in avoid or any(other.getsockname()[1] == port for other in socks):
            sock.close()
            continue
        socks.append(sock)
    return [sock.getsockname()[1] for sock in socks], socks


def port_refused(port):
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=0.25):
            return False
    except OSError:
        return True


def quote(value):
    return json.dumps(str(value), ensure_ascii=False)


def render_config(ports, urls, data_dir):
    admin_port, demo_port, other_port, disabled_port = ports
    return (
        "version: 1\n"
        f"data_dir: {quote(data_dir)}\n"
        "admin:\n"
        f"  listen: {quote('127.0.0.1:%d' % admin_port)}\n"
        "health:\n"
        "  enabled: false\n"
        "retry:\n"
        "  mode: connect\n"
        "  max_attempts: 2\n"
        "http:\n"
        "  connect_timeout: 500ms\n"
        "groups:\n"
        "  - name: demo\n"
        f"    listen: {quote('127.0.0.1:%d' % demo_port)}\n"
        '    comment: "synthetic-demo"\n'
        "    upstreams:\n"
        "      - name: primary\n"
        f"        url: {quote(urls['primary'])}\n"
        "        priority: 10\n"
        "        enabled: true\n"
        "      - name: backup\n"
        f"        url: {quote(urls['backup'])}\n"
        "        priority: 20\n"
        "  - name: other\n"
        f"    listen: {quote('127.0.0.1:%d' % other_port)}\n"
        '    comment: "synthetic-other"\n'
        "    upstreams:\n"
        "      - name: extra\n"
        f"        url: {quote(urls['extra'])}\n"
        "        priority: 10\n"
        "  - name: disabled\n"
        f"    listen: {quote('127.0.0.1:%d' % disabled_port)}\n"
        '    comment: "synthetic-disabled"\n'
        "    upstreams:\n"
        "      - name: candidate\n"
        f"        url: {quote(urls['candidate'])}\n"
        "        priority: 10\n"
        "        enabled: false\n"
        "      - name: fallback\n"
        f"        url: {quote(urls['fallback'])}\n"
        "        priority: 20\n"
        "        enabled: true\n"
    )


def upstream_enabled_in_yaml(text, name):
    pattern = re.compile(r"^\s*(?:-\s*)?name:\s*[\"']?" + re.escape(name) + r"[\"']?\s*$")
    lines = text.splitlines()
    for index, line in enumerate(lines):
        if not pattern.match(line):
            continue
        base_indent = len(line) - len(line.lstrip())
        enabled = None
        for nxt in lines[index + 1:]:
            if not nxt.strip() or nxt.lstrip().startswith("#"):
                continue
            indent = len(nxt) - len(nxt.lstrip())
            if indent <= base_indent:
                break
            match = re.match(r"^\s*enabled:\s*(true|false)\s*(?:#.*)?$", nxt)
            if match:
                enabled = match.group(1) == "true"
                break
        return True if enabled is None else enabled
    raise AssertionError("upstream %s not found in saved config" % name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    binary = Path(args.binary).resolve(strict=True)

    task = Path(tempfile.mkdtemp(prefix="linkgate-panel-safety-"))
    os.chmod(task, 0o700)
    home = task / "home"
    tmp = task / "tmp"
    data_dir = task / "data"
    for directory in (home, tmp):
        directory.mkdir(mode=0o700)
        os.chmod(directory, 0o700)
    # data_dir is created by the isolated kernel together with its token.
    config = task / "config.yaml"
    backup = Path(str(config) + ".bak")
    kernel_log = task / "kernel.log"

    ports, reservations = reserve_ports(6)
    admin_port, demo_port, other_port, disabled_port, added_port, preview_port = ports

    recorders = {}
    servers = []
    proc = None
    log_handle = None
    token = ""
    passed = {}

    def start_mock(label):
        server = ThreadingHTTPServer(("127.0.0.1", 0), MockUpstream)
        server.daemon_threads = True
        rec = Recorder(label)
        server.recorder = rec
        servers.append(server)
        recorders[label] = rec
        threading.Thread(target=server.serve_forever, daemon=True).start()
        return server, rec

    def all_counts():
        return {label: rec.snapshot() for label, rec in recorders.items()}

    def http_call(port, method, path, body=None, headers=None, content_type=None,
                  staff=False, timeout=5.0):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
        merged = {"Connection": "close", "User-Agent": "curl/linkgate-panel-safety-synthetic"}
        if staff and token:
            merged["X-Linkgate-Token"] = token
        if body is not None:
            if isinstance(body, str):
                body = body.encode("utf-8")
            if content_type:
                merged["Content-Type"] = content_type
        if headers:
            merged.update(headers)
        try:
            conn.request(method, path, body=body, headers=merged)
            response = conn.getresponse()
            raw = response.read()
            hdrs = {name.lower(): value for name, value in response.getheaders()}
            result = Reply(response.status, hdrs, raw)
        finally:
            conn.close()
        if staff and token:
            # Never print or return a kernel credential if it is unexpectedly echoed.
            check(token.encode("utf-8") not in raw, "admin response echoed the kernel token", passed)
        return result

    def api(method, path, body=None, headers=None, content_type=None, timeout=5.0):
        return http_call(admin_port, method, path, body, headers, content_type,
                         staff=True, timeout=timeout)

    def proxy(port, method, path, body=None, content_type=None, timeout=5.0):
        return http_call(port, method, path, body, None, content_type,
                         staff=False, timeout=timeout)

    def get_config():
        reply = api("GET", API + "/config")
        check(reply.status == 200, "GET /config expected 200, got %d" % reply.status, passed)
        body = reply.json()
        etag = reply.headers.get("etag", "")
        revision = body.get("revision")
        yaml_text = body.get("yaml")
        check(isinstance(etag, str) and len(etag) > 2 and etag.startswith('"') and etag.endswith('"')
              and not etag.lower().startswith("w/"),
              "GET /config must return a strong quoted ETag: %r" % (etag,),
              passed, "strong_etag")
        check(revision is not None and str(revision) != "",
              "GET /config must return a revision", passed, "config_revision")
        check(isinstance(yaml_text, str) and yaml_text.strip() != "",
              "GET /config must return saved YAML", passed)
        return yaml_text, etag, revision, body

    def get_status():
        reply = api("GET", API + "/status")
        check(reply.status == 200, "GET /status expected 200, got %d" % reply.status, passed)
        return reply.json()

    def group_state(name):
        for group in get_status().get("groups", []):
            if group.get("name") == name:
                return group
        raise AssertionError("status is missing group %s" % name)

    def line_state(group, name):
        for line in group.get("upstreams", []):
            if line.get("name") == name:
                return line
        raise AssertionError("status is missing line %s/%s" % (group.get("name"), name))

    def stats_group(name):
        reply = api("GET", API + "/stats")
        check(reply.status == 200, "GET /stats expected 200, got %d" % reply.status, passed)
        for group in reply.json().get("groups", []):
            if group.get("name") == name:
                return group
        raise AssertionError("stats is missing group %s" % name)

    def toggle(name, line, enabled):
        yaml_text, etag, revision, _ = get_config()
        del yaml_text, revision
        path = "%s/toggle?group=%s&upstream=%s&enabled=%s" % (
            API, name, line, "true" if enabled else "false")
        return api("POST", path, headers={"If-Match": etag})

    def preview(draft, etag, revision):
        reply = api("POST", API + "/config/preview", draft.encode("utf-8"),
                    headers={"If-Match": etag}, content_type=YAML_TYPE)
        mode = "yaml"
        if reply.status in (400, 415):
            second = api("POST", API + "/config/preview",
                         json.dumps({"yaml": draft}).encode("utf-8"),
                         headers={"If-Match": etag}, content_type=JSON_TYPE)
            reply, mode = second, "json"
        return reply, mode

    try:
        primary_server, primary_rec = start_mock("primary")
        backup_server, backup_rec = start_mock("backup")
        extra_server, extra_rec = start_mock("extra")
        candidate_server, candidate_rec = start_mock("candidate")
        fallback_server, fallback_rec = start_mock("fallback")
        added_server, added_rec = start_mock("added")
        bait_server, bait_rec = start_mock("bait")

        urls = {
            "primary": "http://127.0.0.1:%d" % primary_server.server_address[1],
            "backup": "http://127.0.0.1:%d" % backup_server.server_address[1],
            "extra": "http://127.0.0.1:%d" % extra_server.server_address[1],
            "candidate": "http://127.0.0.1:%d" % candidate_server.server_address[1],
            "fallback": "http://127.0.0.1:%d" % fallback_server.server_address[1],
        }
        yaml0 = render_config(
            (admin_port, demo_port, other_port, disabled_port), urls, data_dir)
        config.write_text(yaml0, encoding="utf-8")
        os.chmod(config, 0o600)
        bait = task / "bait-ca.pem"
        bait.write_text("-----BEGIN CERTIFICATE-----\nsynthetic-invalid\n-----END CERTIFICATE-----\n",
                        encoding="utf-8")
        os.chmod(bait, 0o600)

        for sock in reservations:
            sock.close()
        reservations.clear()
        log_handle = kernel_log.open("xb")
        os.chmod(kernel_log, 0o600)
        env = {
            "HOME": str(home),
            "TMPDIR": str(tmp),
            "TMP": str(tmp),
            "TEMP": str(tmp),
            "PATH": "/usr/bin:/bin",
            "TZ": "UTC",
        }
        proc = subprocess.Popen(
            [str(binary), "-config", str(config)],
            stdout=log_handle, stderr=subprocess.STDOUT,
            stdin=subprocess.DEVNULL, env=env, cwd=str(task), close_fds=True)

        for _ in range(150):
            if proc.poll() is not None:
                raise RuntimeError("isolated kernel exited before ready; work dir kept")
            token_file = data_dir / "admin.token"
            if token_file.exists():
                token = token_file.read_text(encoding="utf-8").strip()
                if token:
                    try:
                        reply = api("GET", API + "/status")
                    except OSError:
                        reply = None
                    if reply is not None and reply.status == 200:
                        break
            time.sleep(0.1)
        else:
            raise RuntimeError("isolated kernel startup timed out; work dir kept")
        check(home.exists() and not any(home.iterdir()), "isolated HOME must stay empty", passed)
        check(tmp.exists() and not any(tmp.iterdir()), "isolated TMPDIR must stay empty", passed)

        # Baseline positive control: the first enabled route receives data.
        yaml_text, etag0, rev0, _ = get_config()
        check(yaml_text == yaml0, "GET /config should expose the saved YAML", passed)
        p0 = primary_rec.snapshot()
        reply = proxy(demo_port, "GET", "/data")
        check(reply.status == 200 and reply.text == "primary",
              "baseline request should reach primary", passed, "positive_baseline")
        check(primary_rec.snapshot()[0] == p0[0] + 1, "baseline primary count", passed)

        # Pure preview: carries current revision/strong ETag; does not write,
        # listen, probe, or load the referenced TLS file.
        yaml_now, etag_now, rev_now, _ = get_config()
        check(port_refused(preview_port), "preview port was unexpectedly already bound", passed)
        disk_before = config.read_bytes()
        backup_before = backup.read_bytes() if backup.exists() else None
        entries_before = sorted(p.name for p in task.iterdir())
        data_entries_before = sorted(p.name for p in data_dir.iterdir())
        counts_before = all_counts()
        preview_draft = yaml_now + (
            "  - name: preview-probe\n"
            f"    listen: {quote('127.0.0.1:%d' % preview_port)}\n"
            "    upstreams:\n"
            "      - name: preview-only\n"
            f"        url: {quote('http://127.0.0.1:%d' % bait_server.server_address[1])}\n"
            f"        tls_ca_file: {quote(bait)}\n"
        )
        preview_reply, preview_mode = preview(preview_draft, etag_now, rev_now)
        check(preview_reply.status == 200,
              "POST /config/preview with current revision/If-Match expected 200, got %d" % preview_reply.status,
              passed, "preview_ok")
        missing_preview = api("POST", API + "/config/preview", preview_draft.encode("utf-8"),
                              content_type=YAML_TYPE)
        check(missing_preview.status == 428,
              "POST /config/preview without If-Match must be 428, got %d" % missing_preview.status,
              passed, "preview_if_match_required")
        check(config.read_bytes() == disk_before, "preview modified saved config", passed)
        check((backup.read_bytes() if backup.exists() else None) == backup_before,
              "preview modified backup", passed)
        check(sorted(p.name for p in task.iterdir()) == entries_before,
              "preview created files", passed)
        check(sorted(p.name for p in data_dir.iterdir()) == data_entries_before,
              "preview created data files", passed)
        check(all_counts() == counts_before, "preview contacted an upstream or loaded a probe", passed)
        check(port_refused(preview_port), "preview bound the draft service port", passed)
        yaml_after_preview, etag_after_preview, rev_after_preview, _ = get_config()
        check(yaml_after_preview == yaml_now, "preview changed config view", passed)
        check(etag_after_preview == etag_now and str(rev_after_preview) == str(rev_now),
              "preview changed revision/ETag", passed)
        check(all(group.get("name") != "preview-probe" for group in get_status().get("groups", [])),
              "preview group became live", passed)

        # Missing If-Match on the dangerous whole-YAML writes must be 428.
        no_match_draft = yaml_now.replace('comment: "synthetic-other"',
                                           'comment: "no-if-match-must-not-save"')
        check(no_match_draft != yaml_now, "synthetic comment marker missing", passed)
        disk_before = config.read_bytes()
        backup_before = backup.read_bytes() if backup.exists() else None
        entries_before = sorted(p.name for p in task.iterdir())
        counts_before = all_counts()
        for method in ("PUT", "POST"):
            reply = api(method, API + "/config", no_match_draft.encode("utf-8"), content_type=YAML_TYPE)
            check(reply.status == 428,
                  "%s /config without If-Match must be 428, got %d" % (method, reply.status),
                  passed, "if_match_required_" + method.lower())
            check(config.read_bytes() == disk_before, "rejected %s changed disk" % method, passed)
            check((backup.read_bytes() if backup.exists() else None) == backup_before,
                  "rejected %s changed backup" % method, passed)
            check(sorted(p.name for p in task.iterdir()) == entries_before,
                  "rejected %s created files" % method, passed)
            check(all_counts() == counts_before, "rejected %s caused traffic" % method, passed)
        check(group_state("other").get("comment") == "synthetic-other",
              "rejected no-If-Match write altered runtime config", passed)

        # Two clients: B accepts a change, A's stale PUT and POST are rejected.
        yaml_a, etag_a, rev_a, _ = get_config()
        yaml_b_view, etag_b, rev_b, _ = get_config()
        check(yaml_b_view == yaml_a and etag_b == etag_a and str(rev_b) == str(rev_a),
              "two readers should see the same revision before writing", passed)
        added_block = (
            "  - name: added\n"
            f"    listen: {quote('127.0.0.1:%d' % added_port)}\n"
            "    upstreams:\n"
            "      - name: added\n"
            f"        url: {quote('http://127.0.0.1:%d' % added_server.server_address[1])}\n"
            "        priority: 10\n"
        )
        yaml_b = yaml_a + added_block
        reply = api("PUT", API + "/config", yaml_b.encode("utf-8"),
                    headers={"If-Match": etag_b}, content_type=YAML_TYPE)
        check(reply.status == 200,
              "fresh client PUT /config with current If-Match expected 200, got %d" % reply.status,
              passed, "fresh_put_200")
        disk_after_b = config.read_bytes()
        backup_after_b = backup.read_bytes() if backup.exists() else None
        check(backup.exists(), "accepted YAML save should keep a .bak", passed)
        check(backup_after_b == yaml_a.encode("utf-8"),
              ".bak should hold the previous accepted generation", passed)
        added_before = added_rec.snapshot()
        reply = proxy(added_port, "GET", "/data")
        check(reply.status == 200 and reply.text == "added",
              "client B's added listener should be live", passed, "stale_keeps_listener")
        check(added_rec.snapshot()[0] == added_before[0] + 1, "added listener traffic", passed)
        yaml_saved, etag_after_b, rev_after_b, saved_groups = get_config()
        check(re.search(r"name:\s*[\"']?added[\"']?", yaml_saved) is not None or any(
            group.get("name") == "added" for group in saved_groups.get("groups", [])),
            "accepted PUT should save added service", passed)
        check(etag_after_b != etag_a and str(rev_after_b) != str(rev_a),
              "accepted save must change revision and ETag", passed)

        stale_draft = yaml_a.replace('comment: "synthetic-other"',
                                     'comment: "stale-a-must-not-apply"')
        check(stale_draft != yaml_a, "stale draft was not changed", passed)
        stale_preview, _ = preview(stale_draft, etag_a, rev_a)
        check(stale_preview.status == 412,
              "stale client POST /config/preview must be 412, got %d" % stale_preview.status,
              passed, "stale_preview_412")
        reply = api("PUT", API + "/config", stale_draft.encode("utf-8"),
                    headers={"If-Match": etag_a}, content_type=YAML_TYPE)
        check(reply.status == 412,
              "stale client PUT /config must be 412, got %d" % reply.status,
              passed, "stale_put_412")
        reply = api("POST", API + "/config", yaml_a.encode("utf-8"),
                    headers={"If-Match": etag_a}, content_type=YAML_TYPE)
        check(reply.status == 412,
              "stale client POST /config must be 412, got %d" % reply.status,
              passed, "stale_post_412")
        check(config.read_bytes() == disk_after_b, "stale write changed disk", passed)
        check((backup.read_bytes() if backup.exists() else None) == backup_after_b,
              "stale write changed backup", passed)
        reply = proxy(added_port, "GET", "/data")
        check(reply.status == 200 and reply.text == "added",
              "stale write closed client B's listener", passed)
        check(added_rec.snapshot()[0] == added_before[0] + 2, "added traffic after stale attempts", passed)
        yaml_after_stale, etag_after_stale, rev_after_stale, _ = get_config()
        check(etag_after_stale == etag_after_b and str(rev_after_stale) == str(rev_after_b),
              "rejected stale write changed revision", passed)

        fresh_yaml, fresh_etag, fresh_rev, _ = get_config()
        check(fresh_yaml == yaml_saved, "refresh should return client B's generation", passed)
        post_draft = fresh_yaml.replace('comment: "synthetic-other"',
                                        'comment: "fresh-a-post"')
        check(post_draft != fresh_yaml, "fresh POST draft was not changed", passed)
        reply = api("POST", API + "/config", post_draft.encode("utf-8"),
                    headers={"If-Match": fresh_etag}, content_type=YAML_TYPE)
        check(reply.status == 200,
              "fresh client POST /config after refresh expected 200, got %d" % reply.status,
              passed, "fresh_post_200")
        check("fresh-a-post" in config.read_text(encoding="utf-8"),
              "fresh POST change was not saved", passed)
        reply = proxy(added_port, "GET", "/data")
        check(reply.status == 200 and reply.text == "added",
              "fresh POST should keep client B's listener", passed)

        # Runtime pause survives unrelated settings/order/comment/reload writes.
        disk_before_toggle = config.read_bytes()
        reply = toggle("demo", "primary", False)
        check(reply.status == 200,
              "runtime pause toggle expected 200, got %d" % reply.status,
              passed, "runtime_pause")
        check(config.read_bytes() == disk_before_toggle,
              "runtime pause must not write config", passed)

        def assert_paused(label):
            group = group_state("demo")
            line = line_state(group, "primary")
            check(line.get("enabled") is False,
                  "%s: runtime enabled must remain false" % label, passed)
            check(line.get("status") == "disabled",
                  "%s: paused line status must be disabled, got %r" % (label, line.get("status")), passed)
            check(group.get("active") == "backup",
                  "%s: active route must stay backup, got %r" % (label, group.get("active")), passed)
            check(stats_group("demo").get("active") == "backup",
                  "%s: stats active must stay backup" % label, passed)
            check(upstream_enabled_in_yaml(config.read_text(encoding="utf-8"), "primary"),
                  "%s: disk demo/primary must stay enabled" % label, passed)
            before_p = primary_rec.snapshot()
            before_b = backup_rec.snapshot()
            data = proxy(demo_port, "GET", "/data")
            check(data.status == 200 and data.text == "backup",
                  "%s: traffic must remain on backup, got HTTP %d body %r" % (label, data.status, data.text[:40]),
                  passed, "pause_survives_" + label)
            check(primary_rec.snapshot() == before_p,
                  "%s: paused primary received traffic" % label, passed)
            check(backup_rec.snapshot()[0] == before_b[0] + 1,
                  "%s: backup should receive exactly one new request" % label, passed)

        assert_paused("after_pause")
        check(config.read_bytes() == disk_before_toggle,
              "runtime pause must not write config; backup contract", passed)

        # settings save
        disk_before = config.read_bytes()
        yaml_s, etag_s, rev_s, _ = get_config()
        del yaml_s, rev_s
        reply = api("PUT", API + "/settings",
                    json.dumps({"log": {"level": "debug"}}).encode("utf-8"),
                    headers={"If-Match": etag_s}, content_type=JSON_TYPE)
        check(reply.status == 200,
              "settings save with current If-Match expected 200, got %d" % reply.status,
              passed, "settings_save")
        check(config.read_bytes() != disk_before, "settings save did not update disk", passed)
        check("debug" in config.read_text(encoding="utf-8"), "settings change missing on disk", passed)
        assert_paused("settings")

        # unrelated service order save
        yaml_o, etag_o, rev_o, _ = get_config()
        del yaml_o, rev_o
        order = ["other", "demo", "disabled", "added"]
        reply = api("PUT", API + "/ui/order",
                    json.dumps({"service_order": order}).encode("utf-8"),
                    headers={"If-Match": etag_o}, content_type=JSON_TYPE)
        check(reply.status == 200,
              "service order save with current If-Match expected 200, got %d" % reply.status,
              passed, "order_save")
        status_after_order = get_status()
        check(status_after_order.get("groups", [{}])[0].get("name") == "other",
              "service order save was not applied", passed)
        assert_paused("order")

        # unrelated comment on another service
        yaml_g, etag_g, rev_g, _ = get_config()
        del yaml_g, rev_g
        reply = api("PUT", API + "/groups",
                    json.dumps({"name": "other", "comment": "unrelated-note"}).encode("utf-8"),
                    headers={"If-Match": etag_g}, content_type=JSON_TYPE)
        check(reply.status == 200,
              "other-service comment save expected 200, got %d" % reply.status,
              passed, "comment_save")
        check(group_state("other").get("comment") == "unrelated-note",
              "other-service comment was not applied", passed)
        assert_paused("comment")

        # unchanged-disk reload
        disk_before_reload = config.read_bytes()
        yaml_r, etag_r, rev_r, _ = get_config()
        del yaml_r, rev_r
        reply = api("POST", API + "/reload", headers={"If-Match": etag_r})
        check(reply.status == 200,
              "reload with current If-Match expected 200, got %d" % reply.status,
              passed, "reload")
        check(config.read_bytes() == disk_before_reload,
              "unchanged-disk reload wrote config", passed)
        assert_paused("reload")

        # positive control: explicit runtime restore on a disk-enabled line works
        reply = toggle("demo", "primary", True)
        check(reply.status == 200,
              "explicit runtime restore expected 200, got %d" % reply.status,
              passed, "pause_restore_positive")
        group = group_state("demo")
        line = line_state(group, "primary")
        check(line.get("enabled") is True and group.get("active") == "primary",
              "explicit runtime restore did not make primary active", passed)
        before_p = primary_rec.snapshot()
        before_b = backup_rec.snapshot()
        data = proxy(demo_port, "GET", "/data")
        check(data.status == 200 and data.text == "primary",
              "restored primary should receive traffic", passed)
        check(primary_rec.snapshot()[0] == before_p[0] + 1, "restored primary count", passed)
        check(backup_rec.snapshot() == before_b, "backup should not receive restored traffic", passed)

        # Disk-disabled line cannot be restored at runtime: 409 and stays off.
        group = group_state("disabled")
        line = line_state(group, "candidate")
        check(line.get("enabled") is False and line.get("status") == "disabled",
              "disk-disabled candidate must start disabled", passed)
        check(group.get("active") == "fallback", "disabled group active must be fallback", passed)
        candidate_before = candidate_rec.snapshot()
        fallback_before = fallback_rec.snapshot()
        data = proxy(disabled_port, "GET", "/data")
        check(data.status == 200 and data.text == "fallback",
              "disk-disabled group should forward to fallback", passed)
        check(candidate_rec.snapshot() == candidate_before, "disk-disabled candidate was used", passed)
        yaml_d, etag_d, rev_d, _ = get_config()
        del yaml_d, rev_d
        reply = api("POST", API + "/toggle?group=disabled&upstream=candidate&enabled=true",
                    headers={"If-Match": etag_d})
        check(reply.status == 409,
              "runtime restore of disk-disabled line must be 409, got %d" % reply.status,
              passed, "disk_disabled_409")
        group = group_state("disabled")
        line = line_state(group, "candidate")
        check(line.get("enabled") is False and line.get("status") == "disabled",
              "disk-disabled candidate became enabled after 409", passed)
        check(group.get("active") == "fallback", "disk-disabled active changed after 409", passed)
        data = proxy(disabled_port, "GET", "/data")
        check(data.status == 200 and data.text == "fallback",
              "disk-disabled group should still forward to fallback", passed)
        check(candidate_rec.snapshot() == candidate_before, "disk-disabled candidate received traffic", passed)
        check(fallback_rec.snapshot()[0] == fallback_before[0] + 2,
              "fallback should receive both baseline and post-409 requests", passed)
        check(not upstream_enabled_in_yaml(config.read_text(encoding="utf-8"), "candidate"),
              "disk candidate enabled flag must stay false", passed)

        # Successful request events must not contain the request path or query.
        route_marker = "synthroute9c4e"
        query_marker = "synthquery2b7d"
        before_p = primary_rec.snapshot()
        data = proxy(demo_port, "GET", "/%s/messages?cred=%s" % (route_marker, query_marker))
        check(data.status == 200 and data.text == "primary",
              "marker request should reach primary", passed, "events_positive_request")
        check(primary_rec.snapshot()[0] == before_p[0] + 1, "marker request primary count", passed)
        check(route_marker in primary_rec.paths[-1] and query_marker in primary_rec.paths[-1],
              "marker path/query did not reach primary (positive control)", passed)
        event_paths = [
            API + "/events?group=demo&limit=500",
            API + "/events?stream=request&group=demo&limit=500",
            API + "/events?stream=state&group=demo&limit=500",
            API + "/status",
            API + "/stats",
        ]
        for path in event_paths:
            reply = api("GET", path)
            check(reply.status == 200, "GET %s expected 200, got %d" % (path, reply.status), passed)
            check(route_marker not in reply.text and query_marker not in reply.text,
                  "request path/query marker leaked in %s" % path.split("?", 1)[0],
                  passed, "events_redact_path")
        events_reply = api("GET", API + "/events?group=demo&limit=500")
        events = events_reply.json().get("events", [])
        check(any(e.get("group") == "demo" and e.get("upstream") == "primary"
                  and e.get("status") == 200 for e in events),
              "positive success event missing after marker request",
              passed, "events_positive_present")

        # Read-then-EOF: primary reads the full POST then drops headers; backup gets 0.
        post_body = b'{"synthetic":"read-then-eof"}'
        before_p = primary_rec.snapshot()
        before_b = backup_rec.snapshot()
        ok_reply = proxy(demo_port, "POST", "/ok", post_body, content_type=JSON_TYPE)
        check(ok_reply.status == 200 and ok_reply.text == "primary",
              "POST positive control should reach primary", passed, "eof_positive_control")
        after_ok_p = primary_rec.snapshot()
        check(after_ok_p[0] == before_p[0] + 1 and after_ok_p[1] == before_p[1] + 1,
              "positive POST primary should receive one full read", passed)
        check(backup_rec.snapshot() == before_b, "positive POST backup should get 0", passed)
        stats_before_drop = stats_group("demo")
        before_p = after_ok_p
        before_b = backup_rec.snapshot()
        drop_reply = proxy(demo_port, "POST", "/drop", post_body, content_type=JSON_TYPE)
        check(drop_reply.status == 502,
              "read-then-EOF must yield 502, got %d" % drop_reply.status,
              passed, "read_then_eof_502")
        after_drop_p = primary_rec.snapshot()
        after_drop_b = backup_rec.snapshot()
        check(after_drop_p[0] == before_p[0] + 1,
              "primary must receive exactly one read-then-EOF attempt, got %d" % (after_drop_p[0] - before_p[0]),
              passed)
        check(after_drop_p[1] == before_p[1] + 1,
              "primary must fully read the POST body once", passed)
        check(after_drop_p[2] == before_p[2] + 1,
              "fake primary must have closed headerless once", passed)
        check(after_drop_b == before_b,
              "backup must receive zero requests after read-then-EOF on primary",
              passed, "eof_backup_zero")
        check(stats_group("demo").get("failover") == stats_before_drop.get("failover"),
              "read-then-EOF must not count as failover to backup", passed)

        output = {
            "checks": passed,
            "counts": {
                "primary_requests": after_drop_p[0],
                "primary_full_reads": after_drop_p[1],
                "primary_headerless": after_drop_p[2],
                "backup_requests": after_drop_b[0],
                "preview_mode": preview_mode,
            },
        }
        result_file = task / "results.json"
        result_file.write_text(json.dumps(output, indent=2, ensure_ascii=False), encoding="utf-8")
        os.chmod(result_file, 0o600)
        print("PASS isolated panel safety smoke: revision/ETag 428/412, pure preview, "
              "pause persistence, disabled 409, read-then-EOF backup 0, event path redaction, "
              "positive controls", flush=True)
        print("kept work dir: %s" % task, flush=True)
    finally:
        for sock in reservations:
            sock.close()
        if proc is not None and proc.poll() is None:
            proc.send_signal(signal.SIGTERM)
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        for server in servers:
            server.shutdown()
            server.server_close()
        if log_handle is not None:
            log_handle.close()


if __name__ == "__main__":
    main()
