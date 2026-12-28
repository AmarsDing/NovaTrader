"""服务间令牌：没配且只听回环时照旧；配了就逐请求核对；没配却对外监听时拒绝启动。"""
import json
import os
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer
from unittest import mock

import app

GOOD = "0123456789abcdef0123456789abcdef"


class InternalTokenTest(unittest.TestCase):
    def setUp(self):
        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), app.Handler)
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.addCleanup(self.httpd.server_close)
        self.addCleanup(self.httpd.shutdown)

    def call(self, path, token=None, body=None):
        req = urllib.request.Request(f"http://127.0.0.1:{self.httpd.server_address[1]}{path}",
                                     data=None if body is None else json.dumps(body).encode())
        if token is not None:
            req.add_header("X-Internal-Token", token)
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        try:
            with opener.open(req, timeout=5) as r:
                return r.status
        except urllib.error.HTTPError as e:
            return e.code

    def test_without_token_loopback_unchanged(self):
        with mock.patch.dict(os.environ, {"NT_INTERNAL_TOKEN": ""}):
            self.assertEqual(self.call("/nope"), 404)
            self.assertEqual(self.call("/nope", body={}), 404)

    def test_token_required_on_every_route(self):
        with mock.patch.dict(os.environ, {"NT_INTERNAL_TOKEN": GOOD}), mock.patch.object(app, "bs_bars", return_value=(200, {})) as fn:
            for bad in (None, "", "x" * 32, GOOD[:-1]):
                self.assertEqual(self.call("/ak/global", token=bad), 401)
                self.assertEqual(self.call("/bs/bars", token=bad, body={"symbols": []}), 401)
            fn.assert_not_called()
            self.assertEqual(self.call("/bs/bars", token=GOOD, body={"symbols": []}), 200)
            self.assertEqual(self.call("/healthz"), 200)
            self.assertEqual(self.call("/healthz/../ak/global"), 401)

    def test_refuses_exposed_or_weak(self):
        with mock.patch.dict(os.environ, {"NT_INTERNAL_TOKEN": ""}):
            for host in ("127.0.0.1", "localhost", "::1"):
                app.check_listen(host)
            for host in ("0.0.0.0", "", "192.168.1.5", "::"):
                with self.assertRaises(SystemExit):
                    app.check_listen(host)
        with mock.patch.dict(os.environ, {"NT_INTERNAL_TOKEN": GOOD}):
            app.check_listen("0.0.0.0")
        with mock.patch.dict(os.environ, {"NT_INTERNAL_TOKEN": "short"}):
            with self.assertRaises(SystemExit):
                app.check_listen("127.0.0.1")


if __name__ == "__main__":
    unittest.main()
