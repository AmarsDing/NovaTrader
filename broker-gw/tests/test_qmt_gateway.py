import unittest

from novatrader_broker.qmt_gateway import DryRunQMTBackend, PROTOCOL, QMTError, QMTGateway


class QMTGatewayTests(unittest.TestCase):
    def setUp(self):
        self.backend = DryRunQMTBackend("QMT_ACC_01")
        self.gw = QMTGateway("QMT_ACC_01", self.backend, mode="SIM")

    def test_submit_idempotency_conflict_and_bse_support(self):
        order = {
            "client_id": "bj-001",
            "symbol": "830799.BJ",
            "side": "buy",
            "price": "15.20",
            "volume": 105,
            "price_type": "opponent",
        }
        first = self.gw.submit(order)
        self.assertEqual(first["state"], "ACKNOWLEDGED")
        self.assertFalse(first["duplicate"])
        self.assertTrue(first["broker_ack"])

        again = self.gw.submit(order)
        self.assertTrue(again["duplicate"])
        self.assertEqual(again["broker_order_id"], first["broker_order_id"])

        with self.assertRaisesRegex(QMTError, "IDENTITY_CONFLICT"):
            self.gw.submit({**order, "volume": 200})

    def test_cancel_health_and_snapshot(self):
        h = self.gw.health()
        self.assertEqual(h["protocol"], PROTOCOL)
        self.assertTrue(h["connected"])
        self.assertFalse(h["can_open_live"])

        self.gw.submit({
            "client_id": "sh-001",
            "symbol": "600519.SH",
            "side": "buy",
            "price": "1500.00",
            "volume": 100,
            "price_type": "best5_cancel",
        })
        cancelled = self.gw.cancel("sh-001")
        self.assertTrue(cancelled["cancelled"])
        self.assertEqual(self.gw.query("sh-001")["state"], "CANCELLED")
        snap = self.gw.snapshot()
        self.assertEqual(snap["account_id"], "QMT_ACC_01")

    def test_disconnected_terminal_fails_closed(self):
        self.backend.connected = False
        with self.assertRaisesRegex(QMTError, "TRANSPORT_UNAVAILABLE_QUERY_ONLY"):
            self.gw.submit({
                "client_id": "sz-001",
                "symbol": "000001.SZ",
                "side": "buy",
                "price": "10.00",
                "volume": 100,
            })


if __name__ == "__main__":
    unittest.main()
